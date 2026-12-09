package shardvault

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	bolt "go.etcd.io/bbolt"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

// compactFreeRatio and compactMinBytes gate which shards are worth rewriting: a
// shard is compacted only when its freelist holds at least a quarter of the file
// (free*4 >= size) and the file is non-trivial, so a healthy shard is skipped
// and the exclusive pause stays bounded to the shards that actually need
// reclaiming. They are vars so a test can lower the size floor.
var (
	compactFreeRatio             = int64(4)
	compactMinBytes              = int64(8) << 20
	recoverCompactionRootRecords = (*engine).recoverRootRecordsLocked
)

const (
	compactingSuffix                 = ".compacting"
	compactedFillPercent             = 1.0
	compactedShardSourceCloseMessage = "compacted shard source close failed"
)

// Compact rewrites the shards whose freelist has grown large, returning the
// freed pages to the OS (UsedBytes already excludes them, but the files keep
// their high-water size until compacted).
func (e *engine) Compact(ctx context.Context) (vault.CompactResult, error) {
	var result vault.CompactResult
	select {
	case e.maintenanceAdmission <- struct{}{}:
	case <-ctx.Done():
		return result, fmt.Errorf("acquire maintenance admission: %w", ctx.Err())
	}
	defer func() { <-e.maintenanceAdmission }()
	if err := e.recoverBeforeMaintenance(ctx); err != nil {
		return result, fmt.Errorf("recover root records before compaction: %w", err)
	}
	if err := acquireGlobalRead(ctx, &e.lifecycle); err != nil {
		return result, err
	}
	defer e.lifecycle.RUnlock()
	e.globalGate.RLock()
	count := len(e.shards)
	e.globalGate.RUnlock()
	for i := range count {
		reclaimed, compacted, err := e.compactShard(ctx, i)
		if err != nil {
			return result, fmt.Errorf("compact shard %d: %w", i, err)
		}
		if compacted {
			result.ShardsCompacted++
			result.BytesReclaimed += reclaimed
		}
	}

	return result, nil
}

func (e *engine) compactShard(ctx context.Context, index int) (int64, bool, error) {
	intent := e.shardLeases.intent(index)
	if err := e.shardLeases.acquireExclusive(ctx, index, intent); err != nil {
		return 0, false, err
	}
	defer e.shardLeases.releaseExclusive(index, intent)
	e.globalGate.RLock()
	db := e.shards[index]
	failure := e.shardFailures[index]
	e.globalGate.RUnlock()
	if failure != nil {
		return 0, false, failure
	}
	before, free, err := shardSizeAndFree(db)
	if err != nil {
		return 0, false, err
	}
	if !worthCompacting(before, free) {
		return 0, false, nil
	}

	path := shardPath(e.dir, index)
	tmp := path + compactingSuffix
	// Compact into a fresh file while the original stays open; any failure here
	// leaves e.shards[index] untouched and serving.
	if err := compactInto(ctx, db, tmp); err != nil {
		return 0, false, err
	}

	reopened, after, err := swapShard(db, tmp, path, index)
	var uncertain *shardDurabilityError
	if errors.As(err, &uncertain) {
		e.globalGate.Lock()
		e.shardFailures[index] = err
		e.globalGate.Unlock()
	}
	if reopened != nil {
		reopened.NoSync = e.deferFsync.Load()
		e.globalGate.Lock()
		e.shards[index] = reopened
		e.scheduleWordFilterRebuild(index)
		e.globalGate.Unlock()
		if err != nil {
			slog.WarnContext(
				ctx,
				compactedShardSourceCloseMessage,
				slog.Int("shard", index),
				slog.Any("error", err),
			)
		}
		return max(before-after, 0), true, nil
	}
	return 0, false, err
}

// worthCompacting reports whether a shard's freelist is large enough that a
// rewrite reclaims meaningful space.
func worthCompacting(size, free int64) bool {
	return size >= compactMinBytes && free*compactFreeRatio >= size
}

// compactInto copies the live pages of src into a fresh temporary file at tmp,
// clearing any stale leftover first. It does not touch src beyond reading it.
func compactInto(ctx context.Context, src *bolt.DB, tmp string) error {
	if err := validateStructuralRoot(src); err != nil {
		return err
	}
	if err := os.Remove(tmp); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("clear stale compaction file: %w", err)
	}

	dst, err := openBolt(tmp, 0o600, openTimeoutOptions())
	if err != nil {
		return fmt.Errorf("open compaction target: %w", err)
	}
	if err := copyShardRecords(ctx, src, dst, shardRecordSelection{
		keeps:       func([]byte, []byte) bool { return true },
		fillPercent: compactedFillPercent,
	}); err != nil {
		_ = dst.Close()
		_ = os.Remove(tmp)

		return fmt.Errorf("compact: %w", err)
	}
	if err := closeCopiedShard(dst); err != nil {
		_ = os.Remove(tmp)

		return fmt.Errorf("close compaction target: %w", err)
	}

	return nil
}

func swapShard(src *bolt.DB, tmp, path string, shard int) (*bolt.DB, int64, error) {
	info, err := os.Stat(tmp)
	if err != nil {
		return nil, 0, fmt.Errorf("inspect compaction target: %w", err)
	}
	reopened, err := openReservedShard(tmp, shard)
	if err != nil {
		_ = os.Remove(tmp)

		return nil, 0, fmt.Errorf("reopen compacted shard %d at %s: %w", shard, tmp, err)
	}
	if err := syncDB(reopened); err != nil {
		_ = closeDB(reopened)
		_ = os.Remove(tmp)

		return nil, 0, fmt.Errorf("sync compacted shard: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = closeDB(reopened)
		_ = os.Remove(tmp)

		return nil, 0, fmt.Errorf("swap shard: %w", err)
	}
	if err := syncShardDirectoryAncestry(filepath.Dir(path)); err != nil {
		_ = closeDB(reopened)
		return nil, 0, &shardDurabilityError{cause: err}
	}
	if err := closeDB(src); err != nil {
		return reopened, info.Size(), fmt.Errorf("close shard: %w", err)
	}

	return reopened, info.Size(), nil
}

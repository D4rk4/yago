package shardvault

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	bolt "go.etcd.io/bbolt"
	boltErrors "go.etcd.io/bbolt/errors"
)

const (
	shardMappingHeadroom     = 2 * shardMappingUnit
	shardMappingCeilingLog   = "vault shard mapping reached its extension limit"
	shardMappingExtensionLog = "vault shard mapping extension failed"
	shardMappingLogInterval  = time.Minute
)

type ShardMappingLimitError struct {
	shard int
	cause error
}

func (err *ShardMappingLimitError) Error() string {
	return fmt.Sprintf("shard %d mapping limit reached: %v", err.shard, err.cause)
}

func (err *ShardMappingLimitError) Unwrap() error { return err.cause }

func (err *ShardMappingLimitError) ShardID() int { return err.shard }

type shardMappingExtensions struct {
	lock    sync.Mutex
	pending [maxShards]bool
	stopped bool
	context context.Context
	cancel  context.CancelFunc
	active  sync.WaitGroup
	logged  [maxShards]time.Time
	slots   chan struct{}
}

func (e *engine) requestShardMappingExtension(index int) {
	extensions := &e.mappingExtensions
	extensions.lock.Lock()
	if extensions.stopped {
		extensions.lock.Unlock()
		return
	}
	if extensions.pending[index] {
		extensions.lock.Unlock()
		return
	}
	if extensions.context == nil {
		extensions.context, extensions.cancel = context.WithCancel(context.Background())
	}
	ctx := extensions.context
	extensions.pending[index] = true
	extensions.active.Add(1)
	extensions.lock.Unlock()
	go func() {
		defer extensions.active.Done()
		if err := e.extendShardMapping(
			ctx,
			index,
		); err != nil &&
			!errors.Is(err, context.Canceled) {
			slog.ErrorContext(context.Background(), shardMappingExtensionLog,
				slog.Int("shard", index), slog.Any("error", err))
		}
	}()
}

func (e *engine) finishShardMappingExtension(index int) {
	extensions := &e.mappingExtensions
	extensions.lock.Lock()
	extensions.pending[index] = false
	extensions.lock.Unlock()
}

func (e *engine) stopShardMappingExtensions() {
	extensions := &e.mappingExtensions
	extensions.lock.Lock()
	extensions.stopped = true
	if extensions.cancel != nil {
		extensions.cancel()
	}
	extensions.lock.Unlock()
	extensions.active.Wait()
}

func (e *engine) completeShardCommits(results []shardCommitResult) error {
	var first error
	for shard, result := range results {
		if !result.written {
			continue
		}
		err := e.observeShardCommit(shard, result)
		if err != nil {
			if first == nil {
				first = err
			} else {
				first = errors.Join(first, err)
			}
		}
	}
	return first
}

func (e *engine) observeShardCommit(shard int, result shardCommitResult) error {
	if errors.Is(result.err, boltErrors.ErrMaxSizeReached) {
		e.requestShardMappingExtension(shard)
		return &ShardMappingLimitError{shard: shard, cause: result.err}
	}
	if result.err == nil && shardMappingNeedsExtension(result.highWater, result.reserve) {
		e.requestShardMappingExtension(shard)
	}
	return result.err
}

func (e *engine) updatePublishedShard(
	shard int,
	database *bolt.DB,
	update func(*bolt.Tx) error,
) error {
	var result shardCommitResult
	result.err = database.Update(func(tx *bolt.Tx) error {
		result = startingShardCommit(tx)
		return update(tx)
	})
	return e.observeShardCommit(shard, result)
}

func shardMappingNeedsExtension(highWater, reserve int64) bool {
	return reserve > 0 && highWater >= reserve-shardMappingHeadroom
}

func nextShardMapping(current, size int64) int64 {
	size = min(size, shardMappingLimit)
	ceiling := max(4*size, 8*shardMappingUnit)
	ceiling = (ceiling + shardMappingUnit - 1) / shardMappingUnit * shardMappingUnit
	next := ceiling
	if current <= ceiling/2 {
		next = 2 * current
	}
	return min(next, shardMappingLimit)
}

func (e *engine) extendShardMapping(ctx context.Context, index int) error {
	if err := e.mappingExtensions.acquireSlot(ctx); err != nil {
		e.finishShardMappingExtension(index)
		return err
	}
	defer e.mappingExtensions.releaseSlot()
	if err := acquireGlobalRead(ctx, &e.lifecycle); err != nil {
		e.finishShardMappingExtension(index)
		return err
	}
	defer e.lifecycle.RUnlock()
	intent := e.shardLeases.intent(index)
	if err := e.shardLeases.acquireExclusive(ctx, index, intent); err != nil {
		e.finishShardMappingExtension(index)
		return err
	}
	defer e.shardLeases.releaseExclusive(index, intent)
	defer e.finishShardMappingExtension(index)
	e.globalGate.RLock()
	database := e.shards[index]
	failure := e.shardFailures[index]
	e.globalGate.RUnlock()
	if failure != nil {
		return failure
	}
	path := shardPath(e.dir, index)
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat shard: %w", err)
	}
	current := int64(database.MaxSize)
	next := nextShardMapping(current, info.Size())
	if next <= current {
		e.logShardMappingCeiling(index, current)
		return nil
	}
	return e.reopenShardMapping(index, database, path, current, next)
}

func (e *engine) reopenShardMapping(
	index int,
	database *bolt.DB,
	path string,
	current, next int64,
) error {
	noSync := database.NoSync
	checkpointShardBeforeReopen(index, database)
	if closeErr := closeDB(database); closeErr != nil {
		failure := fmt.Errorf("close shard before mapping extension: %w", closeErr)
		e.globalGate.Lock()
		e.shardFailures[index] = failure
		e.globalGate.Unlock()
		return failure
	}
	reopened, err := openShardMapping(path, index, next)
	if err != nil {
		var reopenErr error
		reopened, reopenErr = openShardMapping(path, index, current)
		if reopenErr != nil {
			failure := errors.Join(
				fmt.Errorf("extend shard %d mapping at %s: %w", index, path, err),
				fmt.Errorf("restore shard %d mapping at %s: %w", index, path, reopenErr),
			)
			e.globalGate.Lock()
			e.shardFailures[index] = failure
			e.globalGate.Unlock()
			return failure
		}
	}
	reopened.NoSync = noSync
	e.globalGate.Lock()
	e.shards[index] = reopened
	e.globalGate.Unlock()
	if err != nil {
		return fmt.Errorf("extend shard %d mapping at %s: %w", index, path, err)
	}
	return nil
}

func (e *engine) logShardMappingCeiling(index int, reserve int64) {
	now := time.Now()
	extensions := &e.mappingExtensions
	extensions.lock.Lock()
	last := extensions.logged[index]
	if !last.IsZero() && now.Sub(last) < shardMappingLogInterval {
		extensions.lock.Unlock()
		return
	}
	extensions.logged[index] = now
	extensions.lock.Unlock()
	slog.ErrorContext(context.Background(), shardMappingCeilingLog,
		slog.Int("shard", index), slog.Int64("reserveBytes", reserve))
}

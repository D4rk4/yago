package shardvault

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	bolt "go.etcd.io/bbolt"
	boltErrors "go.etcd.io/bbolt/errors"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

// churnedEngine fills the store with incompressible records and deletes all but
// a handful, leaving shards whose files are large but mostly free pages — the
// state worthCompacting accepts once the size floor is lowered.
func churnedEngine(t *testing.T) *engine {
	t.Helper()
	e := openTestEngine(t)
	ctx := context.Background()
	if err := e.Update(ctx, func(txn vault.EngineTxn) error {
		b := txn.Bucket(testBucket)
		for i := range 1500 {
			val := []byte(incompressibleValue(uint64(i)))
			if err := b.Put(vault.Key(fmt.Sprintf("k-%05d", i)), val); err != nil {
				return fmt.Errorf("put: %w", err)
			}
		}

		return nil
	}); err != nil {
		t.Fatalf("populate: %v", err)
	}
	if err := e.Update(ctx, func(txn vault.EngineTxn) error {
		b := txn.Bucket(testBucket)
		for i := 40; i < 1500; i++ {
			if err := b.Delete(vault.Key(fmt.Sprintf("k-%05d", i))); err != nil {
				return fmt.Errorf("delete: %w", err)
			}
		}

		return nil
	}); err != nil {
		t.Fatalf("prune: %v", err)
	}

	return e
}

func firstCompactableShard(t *testing.T, e *engine) int {
	t.Helper()
	for i := range e.shards {
		size, free, err := shardSizeAndFree(e.shards[i])
		if err == nil && worthCompacting(size, free) {
			return i
		}
	}
	t.Fatal("no compactable shard after churn")

	return -1
}

// newBoltFileHandle opens an empty bbolt file and returns the handle with its
// path, for swapShard tests that need a real file at the destination path.
func newBoltFileHandle(t *testing.T) (*bolt.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "shard.vlt")
	db, err := bolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatalf("open shard file: %v", err)
	}

	return db, path
}

func TestCompactContextCancelled(t *testing.T) {
	e := churnedEngine(t)
	defer swapCompactMinBytes(8 << 10)()
	before, source := maintenanceLayout(t, e)
	probe := &cancellationRaceContext{Context: context.Background(), cancelAt: 1 << 30}
	if err := e.recoverBeforeMaintenance(probe); err != nil {
		t.Fatal(err)
	}
	var gate sync.RWMutex
	if err := acquireGlobalRead(probe, &gate); err != nil {
		t.Fatal(err)
	}
	gate.RUnlock()
	ctx := &cancellationRaceContext{Context: context.Background(), cancelAt: probe.calls.Load() + 1}
	result, err := e.Compact(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("compact cancellation = %v", err)
	}
	if result.ShardsCompacted != 0 || result.BytesReclaimed != 0 {
		t.Fatalf("cancelled compaction = %+v", result)
	}
	assertCancelledMaintenanceLayout(t, e, before, source)
	if result, err := e.Compact(t.Context()); err != nil || result.ShardsCompacted == 0 {
		t.Fatalf("compaction after cancellation = %+v, %v", result, err)
	}
}

func TestCompactShardMeasureError(t *testing.T) {
	e := openTestEngine(t)
	closeShards(e.shards)
	_, err := e.Compact(context.Background())
	assertErr(t, err, "compact closed shards")
}

func TestCompactShardCompactIntoError(t *testing.T) {
	e := churnedEngine(t)
	defer swapCompactMinBytes(8 << 10)()
	idx := firstCompactableShard(t, e)
	swapOpenBolt(t, func(string, os.FileMode, *bolt.Options) (*bolt.DB, error) {
		return nil, errCov
	})
	_, _, err := e.compactShard(context.Background(), idx)
	assertErr(t, err, "compact into failure")
}

func TestCompactShardSwapError(t *testing.T) {
	e := churnedEngine(t)
	defer swapCompactMinBytes(8 << 10)()
	idx := firstCompactableShard(t, e)
	key := keyForShard(t, e, idx)
	if err := e.Update(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket(testBucket).Put(key, []byte("retained"))
	}); err != nil {
		t.Fatal(err)
	}
	original := e.shards[idx]
	real := syncDB
	syncDB = func(database *bolt.DB) error {
		if database != original {
			return errCov
		}
		return real(database)
	}
	t.Cleanup(func() { syncDB = real })
	reclaimed, compacted, err := e.compactShard(t.Context(), idx)
	if !errors.Is(err, errCov) || reclaimed != 0 || compacted || e.shards[idx] != original {
		t.Fatalf("failed swap = %d, %t, %v", reclaimed, compacted, err)
	}
	if err := e.View(t.Context(), func(tx vault.EngineTxn) error {
		if got := tx.Bucket(testBucket).Get(key); string(got) != "retained" {
			return fmt.Errorf("retained value = %q", got)
		}
		return nil
	}); err != nil {
		t.Fatalf("original shard did not serve its record: %v", err)
	}
}

func TestCompactCountsPublishedShardWhenSourceCloseFails(t *testing.T) {
	for _, closeFailure := range []bool{false, true} {
		name := "clean close"
		if closeFailure {
			name = "close failure"
		}
		t.Run(name, func(t *testing.T) { testPublishedCompactionAccounting(t, closeFailure) })
	}
}

func testPublishedCompactionAccounting(t *testing.T, closeFailure bool) {
	e := openTestEngine(t)
	defer swapCompactMinBytes(8 << 10)()
	populateCompactableShard(t, e, 0)
	populateCompactableShard(t, e, 1)
	key := keyForShard(t, e, 0)
	if err := e.Update(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket(testBucket).Put(key, []byte("retained"))
	}); err != nil {
		t.Fatal(err)
	}
	original := e.shards[0]
	second := e.shards[1]
	before, _, err := shardSizeAndFree(original)
	if err != nil {
		t.Fatal(err)
	}
	failure := errors.New("synthetic source close failure")
	savedClose := closeDB
	if closeFailure {
		closeDB = func(database *bolt.DB) error {
			if database == original {
				if err := savedClose(database); err != nil {
					return err
				}
				return failure
			}
			return savedClose(database)
		}
	}
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	result, compactErr := e.Compact(t.Context())
	closeDB = savedClose
	slog.SetDefault(previous)
	if compactErr != nil {
		t.Fatalf("compaction error = %v", compactErr)
	}
	after, err := os.Stat(shardPath(e.dir, 0))
	if err != nil {
		t.Fatal(err)
	}
	if e.shards[0] == original || e.shards[1] == second || result.ShardsCompacted < 2 ||
		result.BytesReclaimed < max(before-after.Size(), 0) || before <= after.Size() {
		t.Fatalf("published compaction = %+v, before=%d after=%d", result, before, after.Size())
	}
	if err := e.View(t.Context(), func(tx vault.EngineTxn) error {
		if got := tx.Bucket(testBucket).Get(key); string(got) != "retained" {
			return fmt.Errorf("retained value = %q", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	assertCompactionCloseWarnings(t, &logs, failure, closeFailure)
}

func assertCompactionCloseWarnings(t *testing.T, logs *bytes.Buffer, failure error, expected bool) {
	t.Helper()
	warnings := 0
	decoder := json.NewDecoder(logs)
	for decoder.More() {
		var record struct {
			Level   string `json:"level"`
			Message string `json:"msg"`
			Shard   int    `json:"shard"`
			Error   string `json:"error"`
		}
		if err := decoder.Decode(&record); err != nil {
			t.Fatal(err)
		}
		if record.Level == "WARN" &&
			record.Message == "compacted shard source close failed" &&
			record.Shard == 0 &&
			strings.Contains(record.Error, failure.Error()) {
			warnings++
		}
	}
	if expected && warnings != 1 || !expected && warnings != 0 {
		t.Fatalf("close warnings = %d", warnings)
	}
}

func TestCompactIntoStaleTmpError(t *testing.T) {
	tmp := filepath.Join(t.TempDir(), "stale"+compactingSuffix)
	mustNonEmptyDir(t, tmp)
	assertErr(
		t,
		compactInto(context.Background(), newSourceShard(t), tmp),
		"clear stale compaction file",
	)
}

func TestCompactIntoCompactError(t *testing.T) {
	tmp := filepath.Join(t.TempDir(), "x"+compactingSuffix)
	assertErr(t, compactInto(context.Background(), newClosedShard(t), tmp), "compact closed src")
}

func TestCompactIntoCloseError(t *testing.T) {
	tmp := filepath.Join(t.TempDir(), "x"+compactingSuffix)
	swapCloseDB(t, func(*bolt.DB) error { return errCov })
	assertErr(
		t,
		compactInto(context.Background(), newSourceShard(t), tmp),
		"close compaction target",
	)
}

func TestSwapShardMissingTargetPreservesSource(t *testing.T) {
	db, path := newBoltFileHandle(t)
	t.Cleanup(func() { _ = db.Close() })
	reopened, _, err := swapShard(db, path+".missing", path, 0)
	assertErr(t, err, "missing compaction target")
	if reopened != nil {
		t.Fatal("missing target returned a replacement")
	}
	if err := db.View(func(*bolt.Tx) error { return nil }); err != nil {
		t.Fatalf("source did not remain open: %v", err)
	}
}

func TestSwapShardRenameFailurePreservesSource(t *testing.T) {
	source, sourcePath := newBoltFileHandle(t)
	t.Cleanup(func() { _ = source.Close() })
	if err := source.Update(func(tx *bolt.Tx) error {
		bucket, err := tx.CreateBucket([]byte(testBucket))
		if err != nil {
			return fmt.Errorf("create source bucket: %w", err)
		}
		return bucket.Put([]byte("key"), []byte("value"))
	}); err != nil {
		t.Fatal(err)
	}
	tmp := sourcePath + compactingSuffix
	if err := compactInto(context.Background(), source, tmp); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(t.TempDir(), "occupied")
	if err := os.Mkdir(destination, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(destination, "marker")
	if err := os.WriteFile(marker, []byte("unchanged"), 0o600); err != nil {
		t.Fatal(err)
	}
	var replacement *bolt.DB
	savedOpen := openBolt
	openBolt = func(path string, mode os.FileMode, options *bolt.Options) (*bolt.DB, error) {
		database, err := savedOpen(path, mode, options)
		if path == tmp && options.InitialMmapSize > 0 {
			replacement = database
		}
		return database, err
	}
	reopened, _, err := swapShard(source, tmp, destination, 0)
	openBolt = savedOpen
	if err == nil || !strings.Contains(err.Error(), "swap shard") || reopened != nil {
		t.Fatalf("swap = %v, %v", reopened, err)
	}
	if _, err := os.Stat(tmp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary file remains: %v", err)
	}
	if replacement == nil {
		t.Fatal("compacted shard was not reopened")
	}
	if err := replacement.View(
		func(*bolt.Tx) error { return nil },
	); !errors.Is(
		err,
		boltErrors.ErrDatabaseNotOpen,
	) {
		t.Fatalf("replacement remains open: %v", err)
	}
	if err := source.View(func(tx *bolt.Tx) error {
		if got := tx.Bucket([]byte(testBucket)).
			Get([]byte("key")); !bytes.Equal(
			got,
			[]byte("value"),
		) {
			return fmt.Errorf("source value = %q", got)
		}
		return nil
	}); err != nil {
		t.Fatalf("source changed: %v", err)
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != "unchanged" {
		t.Fatalf("destination changed: %q, %v", got, err)
	}
}

func TestSwapShardRenameAndReopenError(t *testing.T) {
	db, path := newBoltFileHandle(t)
	swapOpenBolt(t, func(string, os.FileMode, *bolt.Options) (*bolt.DB, error) {
		return nil, errCov
	})
	reopened, _, err := swapShard(db, path+".missing", path, 0)
	assertErr(t, err, "swap rename and reopen")
	if reopened != nil {
		t.Fatal("failed reopen must return no handle")
	}
}

func TestSwapShardReopenCompactedError(t *testing.T) {
	db, path := newBoltFileHandle(t)
	tmp := path + compactingSuffix
	if err := os.WriteFile(tmp, []byte("compacted"), 0o600); err != nil {
		t.Fatalf("write tmp: %v", err)
	}
	swapOpenBolt(t, func(string, os.FileMode, *bolt.Options) (*bolt.DB, error) {
		return nil, errCov
	})
	reopened, _, err := swapShard(db, tmp, path, 0)
	assertErr(t, err, "reopen compacted shard")
	if reopened != nil {
		t.Fatal("failed reopen must return no handle")
	}
}

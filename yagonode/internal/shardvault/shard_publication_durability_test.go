package shardvault

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	bolt "go.etcd.io/bbolt"
	boltErrors "go.etcd.io/bbolt/errors"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestSplitDirectorySyncFailureKeepsSourceRouting(t *testing.T) {
	e := openTestEngine(t)
	want := writeRecords(t, e, 300)
	failure := errors.New("directory sync refused")
	saved := syncShardFile
	syncShardFile = func(*os.File) error { return failure }
	grew, err := e.SplitStep(t.Context())
	syncShardFile = saved
	if grew || !errors.Is(err, failure) {
		t.Fatalf("split = %t, %v", grew, err)
	}
	if len(e.shards) != 8 || e.level != 3 || e.split != 0 {
		t.Fatal("routing changed after destination sync failure")
	}
	assertSameRecords(t, want, readAllRecords(t, e))
	if grew, err := e.SplitStep(t.Context()); !grew || err != nil {
		t.Fatalf("retry split = %t, %v", grew, err)
	}
	assertSameRecords(t, want, readAllRecords(t, e))
}

func TestSplitCopyCancellationKeepsSourceRouting(t *testing.T) {
	e := openTestEngine(t)
	want := writeRecords(t, e, 80)
	manifest, source := maintenanceLayout(t, e)
	ctx, cancel := context.WithCancel(t.Context())
	savedOpen := openBolt
	openBolt = func(path string, mode os.FileMode, options *bolt.Options) (*bolt.DB, error) {
		database, err := savedOpen(path, mode, options)
		if path == shardPath(e.dir, 8)+splittingSuffix && options.InitialMmapSize == 0 {
			cancel()
		}
		return database, err
	}
	t.Cleanup(func() { openBolt = savedOpen })
	grew, err := e.SplitStep(ctx)
	openBolt = savedOpen
	if grew || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled split = %t, %v", grew, err)
	}
	assertCancelledMaintenanceLayout(t, e, manifest, source)
	if _, err := os.Stat(shardPath(e.dir, 8) + splittingSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("split temporary file remains: %v", err)
	}
	assertSameRecords(t, want, readAllRecords(t, e))
	if grew, err := e.SplitStep(t.Context()); !grew || err != nil {
		t.Fatalf("split after cancellation = %t, %v", grew, err)
	}
	assertSameRecords(t, want, readAllRecords(t, e))
}

func TestSplitCopyFailureKeepsSourceRouting(t *testing.T) {
	e := openTestEngine(t)
	want := writeRecords(t, e, 80)
	manifest, source := maintenanceLayout(t, e)
	failure := errors.New("split bucket creation refused")
	savedCreate := createBucketIfNotExists
	createBucketIfNotExists = func(*bolt.Tx, []byte) (*bolt.Bucket, error) {
		return nil, failure
	}
	t.Cleanup(func() { createBucketIfNotExists = savedCreate })
	grew, err := e.SplitStep(t.Context())
	createBucketIfNotExists = savedCreate
	if grew || !errors.Is(err, failure) {
		t.Fatalf("split = %t, %v", grew, err)
	}
	assertCancelledMaintenanceLayout(t, e, manifest, source)
	if _, err := os.Stat(shardPath(e.dir, 8) + splittingSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("split temporary file remains: %v", err)
	}
	assertSameRecords(t, want, readAllRecords(t, e))
	if grew, err := e.SplitStep(t.Context()); !grew || err != nil {
		t.Fatalf("split after copy recovery = %t, %v", grew, err)
	}
	assertSameRecords(t, want, readAllRecords(t, e))
}

func TestSplitFileSyncFailureKeepsSourceRouting(t *testing.T) {
	e := openTestEngine(t)
	want := writeRecords(t, e, 80)
	manifest, source := maintenanceLayout(t, e)
	failure := errors.New("split file sync refused")
	savedSync := syncDB
	var target *bolt.DB
	syncDB = func(database *bolt.DB) error {
		target = database
		return failure
	}
	t.Cleanup(func() { syncDB = savedSync })
	grew, err := e.SplitStep(t.Context())
	syncDB = savedSync
	if grew || !errors.Is(err, failure) {
		t.Fatalf("split = %t, %v", grew, err)
	}
	if target == nil {
		t.Fatal("split destination was not synced")
	}
	if err := target.View(func(*bolt.Tx) error { return nil }); !errors.Is(
		err, boltErrors.ErrDatabaseNotOpen,
	) {
		t.Fatalf("split destination remains open: %v", err)
	}
	assertCancelledMaintenanceLayout(t, e, manifest, source)
	if _, err := os.Stat(shardPath(e.dir, 8) + splittingSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("split temporary file remains: %v", err)
	}
	assertSameRecords(t, want, readAllRecords(t, e))
	if grew, err := e.SplitStep(t.Context()); !grew || err != nil {
		t.Fatalf("split after sync recovery = %t, %v", grew, err)
	}
	assertSameRecords(t, want, readAllRecords(t, e))
}

func TestSplitManifestSyncFailureBlocksAffectedShard(t *testing.T) {
	e := openTestEngine(t)
	want := writeRecords(t, e, 300)
	key := keyForShard(t, e, 0)
	other := keyForShard(t, e, 1)
	failure := errors.New("manifest directory sync refused")
	saved := syncManifestFile
	syncManifestFile = func(file *os.File) error {
		info, err := file.Stat()
		if err != nil {
			return fmt.Errorf("stat sync target: %w", err)
		}
		if info.IsDir() {
			return failure
		}
		return saved(file)
	}
	grew, err := e.SplitStep(t.Context())
	syncManifestFile = saved
	if grew || !errors.Is(err, failure) {
		t.Fatalf("split = %t, %v", grew, err)
	}
	if err := e.View(t.Context(), func(tx vault.EngineTxn) error {
		_ = tx.Bucket(testBucket).Get(key)
		return nil
	}); !errors.Is(err, failure) {
		t.Fatalf("affected shard read = %v", err)
	}
	if err := e.Update(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket(testBucket).Put(other, []byte("after"))
	}); err != nil {
		t.Fatalf("unrelated shard write: %v", err)
	}
	want[string(other)] = "after"
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := openEngine(e.dir, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	assertSameRecords(t, want, readAllRecords(t, reopened))
}

func TestCompactionFileSyncFailureKeepsSourceRouting(t *testing.T) {
	e := churnedEngine(t)
	defer swapCompactMinBytes(8 << 10)()
	shard := firstCompactableShard(t, e)
	want := readAllRecords(t, e)
	manifest, source := maintenanceLayout(t, e)
	original := e.shards[shard]
	failure := errors.New("compaction file sync refused")
	savedSync := syncDB
	var target *bolt.DB
	syncDB = func(database *bolt.DB) error {
		target = database
		return failure
	}
	t.Cleanup(func() { syncDB = savedSync })
	_, compacted, err := e.compactShard(t.Context(), shard)
	syncDB = savedSync
	if compacted || !errors.Is(err, failure) {
		t.Fatalf("compaction = %t, %v", compacted, err)
	}
	if target == nil {
		t.Fatal("compaction destination was not synced")
	}
	if err := target.View(func(*bolt.Tx) error { return nil }); !errors.Is(
		err, boltErrors.ErrDatabaseNotOpen,
	) {
		t.Fatalf("compaction destination remains open: %v", err)
	}
	if e.shards[shard] != original || e.shardFailures[shard] != nil {
		t.Fatal("compaction changed the source")
	}
	assertCancelledMaintenanceLayout(t, e, manifest, source)
	if _, err := os.Stat(
		shardPath(e.dir, shard) + compactingSuffix,
	); !errors.Is(
		err,
		os.ErrNotExist,
	) {
		t.Fatalf("compaction temporary file remains: %v", err)
	}
	assertSameRecords(t, want, readAllRecords(t, e))
	if _, compacted, err := e.compactShard(t.Context(), shard); !compacted || err != nil {
		t.Fatalf("compaction after sync recovery = %t, %v", compacted, err)
	}
	assertSameRecords(t, want, readAllRecords(t, e))
}

func TestCompactionDirectorySyncFailureBlocksAffectedShard(t *testing.T) {
	e := churnedEngine(t)
	defer swapCompactMinBytes(8 << 10)()
	shard := firstCompactableShard(t, e)
	key := keyForShard(t, e, shard)
	other := keyForShard(t, e, (shard+1)%len(e.shards))
	want := readAllRecords(t, e)
	failure := errors.New("compaction directory sync refused")
	saved := syncShardFile
	syncShardFile = func(*os.File) error { return failure }
	_, _, err := e.compactShard(context.Background(), shard)
	syncShardFile = saved
	if !errors.Is(err, failure) {
		t.Fatalf("compaction error = %v", err)
	}
	if err := e.View(t.Context(), func(tx vault.EngineTxn) error {
		_ = tx.Bucket(testBucket).Get(key)
		return nil
	}); !errors.Is(err, failure) {
		t.Fatalf("affected shard read = %v", err)
	}
	if err := e.Update(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket(testBucket).Put(other, []byte("after"))
	}); err != nil {
		t.Fatalf("unrelated shard write: %v", err)
	}
	want[string(other)] = "after"
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := openEngine(e.dir, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	assertSameRecords(t, want, readAllRecords(t, reopened))
}

func TestMaintenanceSyncsPublishedDirectories(t *testing.T) {
	e := openTestEngine(t)
	var shardDirectories []string
	savedShard := syncShardFile
	syncShardFile = func(file *os.File) error {
		shardDirectories = append(shardDirectories, file.Name())
		return savedShard(file)
	}
	var manifestDirectories []string
	savedManifest := syncManifestFile
	syncManifestFile = func(file *os.File) error {
		info, err := file.Stat()
		if err != nil {
			return fmt.Errorf("stat sync target: %w", err)
		}
		if info.IsDir() {
			manifestDirectories = append(manifestDirectories, file.Name())
		}
		return savedManifest(file)
	}
	grew, err := e.SplitStep(t.Context())
	syncShardFile, syncManifestFile = savedShard, savedManifest
	if !grew || err != nil {
		t.Fatalf("split = %t, %v", grew, err)
	}
	if len(shardDirectories) == 0 || shardDirectories[0] != filepath.Dir(shardPath(e.dir, 8)) {
		t.Fatalf("shard directories = %v", shardDirectories)
	}
	if len(manifestDirectories) == 0 || manifestDirectories[0] != e.dir {
		t.Fatalf("manifest directories = %v", manifestDirectories)
	}
}

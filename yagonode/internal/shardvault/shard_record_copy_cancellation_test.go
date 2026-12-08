package shardvault

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	bolt "go.etcd.io/bbolt"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type countdownContext struct {
	context.Context
	remaining int
}

func (c *countdownContext) Err() error {
	if c.remaining == 0 {
		return context.Canceled
	}
	c.remaining--

	return nil
}

func newFilledShard(t *testing.T, records int, valueBytes int) *bolt.DB {
	t.Helper()
	db, err := bolt.Open(filepath.Join(t.TempDir(), "filled.db"), 0o600, nil)
	if err != nil {
		t.Fatalf("open filled shard: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	value := make([]byte, valueBytes)
	if err := db.Update(func(tx *bolt.Tx) error {
		bucket, createErr := tx.CreateBucket([]byte(testBucket))
		if createErr != nil {
			return fmt.Errorf("create bucket: %w", createErr)
		}
		for record := range records {
			if putErr := bucket.Put([]byte(fmt.Sprintf("k%06d", record)), value); putErr != nil {
				return fmt.Errorf("put: %w", putErr)
			}
		}

		return nil
	}); err != nil {
		t.Fatal(err)
	}

	return db
}

func shardBucketStats(t *testing.T, db *bolt.DB) bolt.BucketStats {
	t.Helper()
	var stats bolt.BucketStats
	if err := db.View(func(tx *bolt.Tx) error {
		stats = tx.Bucket([]byte(testBucket)).Stats()

		return nil
	}); err != nil {
		t.Fatal(err)
	}

	return stats
}

func openCompactedShard(t *testing.T, path string) *bolt.DB {
	t.Helper()
	db, err := bolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatalf("open compacted shard: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	return db
}

func TestCompactIntoCopiesEveryRecordAcrossBatches(t *testing.T) {
	smallSplitTx(t)
	source := newFilledShard(t, 40, 8)
	tmp := filepath.Join(t.TempDir(), "x"+compactingSuffix)
	if err := compactInto(context.Background(), source, tmp); err != nil {
		t.Fatalf("compact: %v", err)
	}
	if got := shardBucketStats(t, openCompactedShard(t, tmp)).KeyN; got != 40 {
		t.Fatalf("compacted records = %d, want 40", got)
	}
}

func TestCompactIntoPacksLeafPagesFully(t *testing.T) {
	source := newFilledShard(t, 2000, 64)
	tmp := filepath.Join(t.TempDir(), "x"+compactingSuffix)
	if err := compactInto(context.Background(), source, tmp); err != nil {
		t.Fatalf("compact: %v", err)
	}
	defaultFill, err := bolt.Open(filepath.Join(t.TempDir(), "default.db"), 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = defaultFill.Close() })
	if err := copyShardRecords(context.Background(), source, defaultFill, shardRecordSelection{
		keeps:       func([]byte, []byte) bool { return true },
		fillPercent: bolt.DefaultFillPercent,
	}); err != nil {
		t.Fatalf("default fill copy: %v", err)
	}
	packed := shardBucketStats(t, openCompactedShard(t, tmp)).LeafPageN
	loose := shardBucketStats(t, defaultFill).LeafPageN
	if packed >= loose {
		t.Fatalf("compacted leaf pages = %d, default fill = %d", packed, loose)
	}
}

func TestCompactIntoRefusesCancellationInsideBucket(t *testing.T) {
	source := newFilledShard(t, 40, 8)
	tmp := filepath.Join(t.TempDir(), "x"+compactingSuffix)
	ctx := &countdownContext{Context: context.Background(), remaining: 3}
	err := compactInto(ctx, source, tmp)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled compaction = %v", err)
	}
	if _, statErr := os.Stat(tmp); !os.IsNotExist(statErr) {
		t.Fatalf("compaction target after cancel: %v", statErr)
	}
	if got := shardBucketStats(t, source).KeyN; got != 40 {
		t.Fatalf("source records after cancel = %d, want 40", got)
	}
}

func TestCopyMovedRecordsRefusesCancellationInsideBucket(t *testing.T) {
	source := newFilledShard(t, 40, 8)
	ctx := &countdownContext{Context: context.Background(), remaining: 3}
	err := copyMovedRecords(ctx, source, newSourceShard(t), 3, 8)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled split copy = %v", err)
	}
}

func movedRecordCount(t *testing.T, db *bolt.DB) int {
	t.Helper()
	moved := 0
	if err := db.View(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte(testBucket)).ForEach(func(k, _ []byte) error {
			if movesDuringSplit(testBucket, vault.Key(k), 3, 8) {
				moved++
			}

			return nil
		})
	}); err != nil {
		t.Fatal(err)
	}

	return moved
}

func TestDeleteMovedRecordsStopsBetweenCleanupBatches(t *testing.T) {
	smallSplitTx(t)
	source := newFilledShard(t, 40, 8)
	moved := movedRecordCount(t, source)
	if moved < 2 {
		t.Fatalf("moved fixture records = %d, want at least 2", moved)
	}
	ctx := &countdownContext{Context: context.Background(), remaining: 1}
	err := (&engine{}).deleteMovedRecords(ctx, source, 0, 3, 8)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled cleanup = %v", err)
	}
	if left := movedRecordCount(t, source); left != moved-1 {
		t.Fatalf("moved records after one batch = %d, want %d", left, moved-1)
	}
	if err := (&engine{}).deleteMovedRecords(context.Background(), source, 0, 3, 8); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if left := movedRecordCount(t, source); left != 0 {
		t.Fatalf("moved records after cleanup = %d, want 0", left)
	}
}

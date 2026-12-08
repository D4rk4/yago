package shardvault

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	bolt "go.etcd.io/bbolt"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestMaintenancePublishesReservedDestinations(t *testing.T) {
	const records = 72
	const recordBytes = 1 << 20

	dir := t.TempDir()
	sourcePath := filepath.Join(dir, "source.vlt")
	source, err := bolt.Open(sourcePath, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = source.Close() })
	value := bytes.Repeat([]byte{0x5a}, recordBytes)
	keys := populateMaintenanceSource(t, source, records, value)

	savedOpen := openBolt
	openBolt = func(path string, mode os.FileMode, options *bolt.Options) (*bolt.DB, error) {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) && options.MaxSize > 0 {
			options.InitialMmapSize = 64 << 20
			options.MaxSize = 64 << 20
		}

		return savedOpen(path, mode, options)
	}
	t.Cleanup(func() { openBolt = savedOpen })

	t.Run("compaction", func(t *testing.T) {
		path := sourcePath + compactingSuffix
		if err := compactInto(context.Background(), source, path); err != nil {
			t.Fatal(err)
		}
		if err := source.Close(); err != nil {
			t.Fatal(err)
		}
		closedSource, err := bolt.Open(sourcePath, 0o600, nil)
		if err != nil {
			t.Fatal(err)
		}
		published, _, err := swapShard(closedSource, path, sourcePath, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = published.Close() }()
		assertMaintenanceReserve(t, published, sourcePath)
		assertMaintenanceRecords(t, published, keys, value)
	})

	t.Run("split", func(t *testing.T) {
		source, err := bolt.Open(sourcePath, 0o600, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = source.Close() }()
		e := &engine{dir: filepath.Join(dir, "split")}
		published, err := e.buildSplitShard(context.Background(), source, 3, 8)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = published.Close() }()
		assertMaintenanceReserve(t, published, shardPath(e.dir, 8))
		assertMaintenanceRecords(t, published, keys, value)
	})
}

func populateMaintenanceSource(
	t *testing.T,
	source *bolt.DB,
	records int,
	value []byte,
) []vault.Key {
	t.Helper()
	keys := make([]vault.Key, 0, records)
	for candidate := 0; len(keys) < records; candidate++ {
		key := vault.Key(fmt.Sprintf("record-%06d", candidate))
		if movesTo(testBucket, key, 3, 8) {
			keys = append(keys, key)
		}
	}
	if err := source.Update(func(tx *bolt.Tx) error {
		bucket, err := tx.CreateBucket([]byte(testBucket))
		if err != nil {
			return fmt.Errorf("create fixture bucket: %w", err)
		}
		for _, key := range keys {
			if err := bucket.Put(key, value); err != nil {
				return fmt.Errorf("put fixture record: %w", err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return keys
}

func TestMaintenanceReservationFailurePreservesSourceAndLayout(t *testing.T) {
	for _, maintenance := range []string{"compaction", "split"} {
		t.Run(maintenance, func(t *testing.T) { testMaintenanceReservationFailure(t, maintenance) })
	}
}

func TestMaintenanceOpenFailureReportsShardAndPath(t *testing.T) {
	for _, maintenance := range []string{"compaction", "split"} {
		t.Run(maintenance, func(t *testing.T) {
			testMaintenanceOpenFailure(t, maintenance, syscall.EINVAL)
		})
	}
}

func testMaintenanceReservationFailure(t *testing.T, maintenance string) {
	testMaintenanceOpenFailure(t, maintenance, syscall.ENOMEM)
}

func testMaintenanceOpenFailure(t *testing.T, maintenance string, cause error) {
	t.Helper()
	e := openTestEngine(t)
	want := writeRecords(t, e, 80)
	beforeManifest, err := os.ReadFile(filepath.Join(e.dir, manifestName))
	if err != nil {
		t.Fatal(err)
	}
	source := e.shards[0]
	beforeInfo, err := os.Stat(shardPath(e.dir, 0))
	if err != nil {
		t.Fatal(err)
	}
	path := shardPath(e.dir, 0) + compactingSuffix
	shard := 0
	if maintenance == "split" {
		path = shardPath(e.dir, 8) + splittingSuffix
		shard = 8
	} else if err := compactInto(context.Background(), source, path); err != nil {
		t.Fatal(err)
	}
	savedOpen := openBolt
	openBolt = func(name string, mode os.FileMode, options *bolt.Options) (*bolt.DB, error) {
		if strings.HasSuffix(name, filepath.Base(path)) && options.InitialMmapSize > 0 {
			return nil, fmt.Errorf("open shard: %w", cause)
		}
		return savedOpen(name, mode, options)
	}
	t.Cleanup(func() { openBolt = savedOpen })
	if maintenance == "split" {
		_, err = e.buildSplitShard(context.Background(), source, e.level, 8)
	} else {
		_, _, err = swapShard(source, path, shardPath(e.dir, 0), 0)
	}
	assertMaintenanceOpenFailure(t, err, cause, path, shard)
	afterInfo, err := os.Stat(shardPath(e.dir, 0))
	if err != nil || !os.SameFile(beforeInfo, afterInfo) {
		t.Fatalf("source file changed: %v", err)
	}
	afterManifest, err := os.ReadFile(filepath.Join(e.dir, manifestName))
	if err != nil || !bytes.Equal(beforeManifest, afterManifest) {
		t.Fatalf("layout changed: %v", err)
	}
	if len(e.shards) != 8 || e.level != 3 || e.split != 0 {
		t.Fatalf(
			"routing changed: level %d split %d shards %d",
			e.level,
			e.split,
			len(e.shards),
		)
	}
	assertSameRecords(t, want, readAllRecords(t, e))
}

func assertMaintenanceOpenFailure(t *testing.T, err, cause error, path string, shard int) {
	t.Helper()
	if !errors.Is(err, cause) || !strings.Contains(err.Error(), fmt.Sprintf("shard %d", shard)) ||
		!strings.Contains(err.Error(), path) {
		t.Fatalf("maintenance open error = %v", err)
	}
	var details reservationFailureDetails
	if errors.Is(cause, syscall.ENOMEM) {
		if !errors.As(err, &details) || details.ShardID() != shard ||
			details.RequestedBytes() != 4<<30 {
			t.Fatalf("reservation details = %v, want shard %d and 4 GiB", err, shard)
		}
	} else if errors.As(err, &details) {
		t.Fatalf("other open failure labeled as reservation: %v", err)
	}
}

func assertMaintenanceReserve(t *testing.T, database *bolt.DB, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	const gib = int64(1) << 30
	want := max(2*info.Size(), 4*gib)
	want = (want + gib - 1) / gib * gib
	if int64(database.MaxSize) != want {
		t.Fatalf(
			"published reserve = %d, want %d from file size %d",
			database.MaxSize,
			want,
			info.Size(),
		)
	}
}

func assertMaintenanceRecords(t *testing.T, database *bolt.DB, keys []vault.Key, value []byte) {
	t.Helper()
	if err := database.View(func(tx *bolt.Tx) error {
		bucket := tx.Bucket([]byte(testBucket))
		if bucket == nil {
			return errors.New("destination bucket missing")
		}
		for _, key := range keys {
			if !bytes.Equal(bucket.Get(key), value) {
				return fmt.Errorf("destination record %s missing or changed", key)
			}
		}

		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

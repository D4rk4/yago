package shardvault

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	bolt "go.etcd.io/bbolt"
)

type reservationFailureDetails interface {
	ShardID() int
	RequestedBytes() int64
}

func TestShardOpenReportsReservationFailure(t *testing.T) {
	savedOpen := openBolt
	openBolt = func(path string, mode os.FileMode, options *bolt.Options) (*bolt.DB, error) {
		if strings.HasSuffix(path, "000000.vlt") && options.InitialMmapSize > 0 {
			return nil, fmt.Errorf("reserve mapping: %w", syscall.ENOMEM)
		}

		return savedOpen(path, mode, options)
	}
	t.Cleanup(func() { openBolt = savedOpen })

	e, err := openEngine(filepath.Join(t.TempDir(), "vault"), 1<<30)
	if e != nil {
		_ = e.Close()
	}
	if !errors.Is(err, syscall.ENOMEM) {
		t.Fatalf("open error = %v, want memory reservation failure", err)
	}
	var details reservationFailureDetails
	if !errors.As(err, &details) {
		t.Fatalf("open error = %v, want typed reservation details", err)
	}
	if details.ShardID() != 0 || details.RequestedBytes() != 4<<30 {
		t.Fatalf(
			"reservation details = shard %d, bytes %d",
			details.ShardID(),
			details.RequestedBytes(),
		)
	}
}

func TestShardOpenReportsOtherFailuresWithoutReservationLabel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "000003.vlt")
	savedOpen := openBolt
	openBolt = func(string, os.FileMode, *bolt.Options) (*bolt.DB, error) {
		return nil, syscall.EINVAL
	}
	t.Cleanup(func() { openBolt = savedOpen })
	_, err := openOrQuarantineShard(path, 3)
	var reservation *ShardReservationError
	if !errors.Is(err, syscall.EINVAL) || errors.As(err, &reservation) ||
		!strings.Contains(err.Error(), "shard 4") || !strings.Contains(err.Error(), path) {
		t.Fatalf("open error = %v", err)
	}
}

func TestShardOpenRejectsBboltMappingCeilingWithoutQuarantine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "000003.vlt")
	database, err := bolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	savedOpen := openBolt
	openBolt = func(path string, mode os.FileMode, options *bolt.Options) (*bolt.DB, error) {
		options.InitialMmapSize = 1 << 48
		options.MaxSize = 1 << 48
		return savedOpen(path, mode, options)
	}
	t.Cleanup(func() { openBolt = savedOpen })
	_, err = openOrQuarantineShard(path, 3)
	openBolt = savedOpen
	if err == nil || !strings.Contains(err.Error(), "mmap too large") {
		t.Fatalf("mapping ceiling error = %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Fatalf("source changed after mapping refusal: %v", err)
	}
	if _, err := os.Stat(path + quarantineSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected quarantine after mapping refusal: %v", err)
	}
	database, err = openOrQuarantineShard(path, 3)
	if err != nil {
		t.Fatalf("open with valid reserve: %v", err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestShardOpenReserveUsesPhysicalFileSize(t *testing.T) {
	const gib = int64(1) << 30
	for _, test := range []struct {
		name string
		size int64
		want int64
	}{
		{name: "empty", size: 0, want: 4 * gib},
		{name: "floor", size: 2 * gib, want: 4 * gib},
		{name: "round up", size: 2*gib + 1, want: 5 * gib},
		{name: "exact", size: 3 * gib, want: 6 * gib},
	} {
		t.Run(test.name, func(t *testing.T) { testShardOpenReserveSize(t, test.size, test.want) })
	}
}

func testShardOpenReserveSize(t *testing.T, size, want int64) {
	path := filepath.Join(t.TempDir(), "000000.vlt")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(size); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	sentinel := errors.New("stop after options")
	var initial, limit int
	savedOpen := openBolt
	openBolt = func(_ string, _ os.FileMode, options *bolt.Options) (*bolt.DB, error) {
		initial, limit = options.InitialMmapSize, options.MaxSize
		return nil, sentinel
	}
	t.Cleanup(func() { openBolt = savedOpen })
	_, err = openOrQuarantineShard(path, 0)
	if !errors.Is(err, sentinel) {
		t.Fatalf("open error = %v, want sentinel", err)
	}
	if int64(initial) != want || int64(limit) != want {
		t.Fatalf("mapping = %d, limit = %d, want %d", initial, limit, want)
	}
}

func TestShardMappingBoundsArithmetic(t *testing.T) {
	if got := initialShardMapping(2 * shardMappingUnit); got != 4*shardMappingUnit {
		t.Fatalf("valid mapping = %d", got)
	}
	const limit = (int64(0xFFFFFFFFFFFF) / shardMappingUnit) * shardMappingUnit
	for _, size := range []int64{limit, math.MaxInt64} {
		if got := initialShardMapping(size); got != limit {
			t.Fatalf("mapping for %d = %d, want %d", size, got, limit)
		}
	}
}

func TestShardOpenRejectsOversizedFileWithoutQuarantine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "000003.vlt")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	limit := (int64(math.MaxInt64) - shardMappingUnit + 1) / 2
	if err := file.Truncate(limit + 1); err != nil {
		_ = file.Close()
		t.Skipf("filesystem cannot create sparse overflow fixture: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = openOrQuarantineShard(path, 3)
	if err == nil || !strings.Contains(err.Error(), "mmap too large") {
		t.Fatalf("oversized shard error = %v", err)
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) || after.Size() != before.Size() {
		t.Fatalf("oversized shard changed: %v", err)
	}
	if _, err := os.Stat(path + quarantineSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("oversized shard was quarantined: %v", err)
	}
}

func TestShardOpenReportsStatFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not-directory")
	if err := os.WriteFile(path, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := openReservedShard(filepath.Join(path, "shard.vlt"), 3)
	if !errors.Is(err, syscall.ENOTDIR) || !strings.Contains(err.Error(), "shard 3") {
		t.Fatalf("stat error = %v", err)
	}
	database, err := openReservedShard(filepath.Join(t.TempDir(), "shard.vlt"), 3)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestShardOpenReservesMapping(t *testing.T) {
	e, err := openEngine(filepath.Join(t.TempDir(), "vault"), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	for index, database := range e.shards {
		if database.MaxSize != 4<<30 {
			t.Fatalf("shard %d reserve = %d, want %d", index, database.MaxSize, int64(4)<<30)
		}
	}
}

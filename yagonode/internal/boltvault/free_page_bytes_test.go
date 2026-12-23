package boltvault

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
	bolterrors "go.etcd.io/bbolt/errors"
)

const (
	freePageFixtureRows     = 256
	freePageFixtureRowBytes = 16 << 10
)

func TestMeasureFreePageBytesSeparatesFreeFromCompactFile(t *testing.T) {
	const payload = int64(freePageFixtureRows * freePageFixtureRowBytes)
	for _, test := range []struct {
		name     string
		deleted  bool
		from, to int64
	}{
		{name: "deleted rows", deleted: true, from: payload, to: 2 * payload},
		{name: "live rows", deleted: false, from: 0, to: 64 << 10},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "measured.db")
			writeFreePageShareFixture(t, path, test.deleted)
			before := readFreePageShareFixture(t, path)

			freeBytes, err := MeasureFreePageBytes(path, time.Second)
			if err != nil {
				t.Fatalf("measure free page bytes: %v", err)
			}
			if freeBytes < test.from || freeBytes > test.to {
				t.Fatalf("free page bytes = %d, want %d to %d", freeBytes, test.from, test.to)
			}
			if !bytes.Equal(before, readFreePageShareFixture(t, path)) {
				t.Fatal("measure changed the file")
			}
		})
	}
}

func TestMeasureFreePageBytesRefusesUnreadableSource(t *testing.T) {
	directory := t.TempDir()
	invalidPath := filepath.Join(directory, "invalid.db")
	if err := os.WriteFile(invalidPath, []byte("invalid"), 0o600); err != nil {
		t.Fatalf("write invalid source: %v", err)
	}
	for _, path := range []string{invalidPath, filepath.Join(directory, "missing.db")} {
		if freeBytes, err := MeasureFreePageBytes(path, time.Second); err == nil || freeBytes != 0 {
			t.Fatalf("measure of %s = %d, %v", filepath.Base(path), freeBytes, err)
		}
	}
	if _, err := os.Stat(filepath.Join(directory, "missing.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("measure created a missing source: %v", err)
	}
}

func TestMeasureFreePageBytesRequiresPositiveLockTimeout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "measured.db")
	writeFreePageShareFixture(t, path, true)
	for _, timeout := range []time.Duration{0, -time.Second} {
		if freeBytes, err := MeasureFreePageBytes(path, timeout); err == nil || freeBytes != 0 {
			t.Fatalf("measure with timeout %v = %d, %v", timeout, freeBytes, err)
		}
	}
	if freeBytes, err := MeasureFreePageBytes(path, 1); err != nil || freeBytes == 0 {
		t.Fatalf("measure with timeout 1 = %d, %v", freeBytes, err)
	}
}

func TestMeasureFreePageBytesStopsAtLockTimeout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "measured.db")
	writer := openCompactedFileCopyTestDatabase(t, path)
	t.Cleanup(func() { _ = writer.Close() })

	_, err := MeasureFreePageBytes(path, time.Millisecond)
	if !errors.Is(err, bolterrors.ErrTimeout) {
		t.Fatalf("measure of locked source = %v", err)
	}
}

func writeFreePageShareFixture(t *testing.T, path string, deleted bool) {
	t.Helper()
	database := openCompactedFileCopyTestDatabase(t, path)
	value := bytes.Repeat([]byte("v"), freePageFixtureRowBytes)
	if err := database.Update(func(transaction *bolt.Tx) error {
		bucket, err := transaction.CreateBucket([]byte("state"))
		if err != nil {
			return fmt.Errorf("create bucket: %w", err)
		}
		for index := range freePageFixtureRows {
			if err := bucket.Put(fmt.Appendf(nil, "row-%03d", index), value); err != nil {
				return fmt.Errorf("write row: %w", err)
			}
		}

		return nil
	}); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	if deleted {
		if err := database.Update(func(transaction *bolt.Tx) error {
			return transaction.DeleteBucket([]byte("state"))
		}); err != nil {
			t.Fatalf("free fixture pages: %v", err)
		}
	}
	if err := database.Close(); err != nil {
		t.Fatalf("close fixture: %v", err)
	}
}

func readFreePageShareFixture(t *testing.T, path string) []byte {
	t.Helper()
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		t.Fatalf("open fixture directory: %v", err)
	}
	defer func() { _ = root.Close() }()
	contents, err := root.ReadFile(filepath.Base(path))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	return contents
}

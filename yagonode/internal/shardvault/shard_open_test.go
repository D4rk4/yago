package shardvault

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	bolt "go.etcd.io/bbolt"
	boltErrors "go.etcd.io/bbolt/errors"
)

func TestShardOpenPreservesHealthyFileAndArchive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "000000.vlt")
	database, err := bolt.Open(path, 0o600, openTimeoutOptions())
	if err != nil {
		t.Fatalf("create shard: %v", err)
	}
	if err := database.Close(); err != nil {
		t.Fatalf("close shard: %v", err)
	}
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read shard: %v", err)
	}
	originalInfo, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat shard: %v", err)
	}
	archive := []byte("previous quarantine evidence")
	if err := os.WriteFile(path+quarantineSuffix, archive, 0o600); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	realOpen := openBolt
	attempts := 0
	swapOpenBolt(t, func(name string, mode os.FileMode, options *bolt.Options) (*bolt.DB, error) {
		attempts++
		return realOpen(name, mode, options)
	})
	opened, err := openOrQuarantineShard(path, 0)
	if err != nil {
		t.Fatalf("open healthy shard: %v", err)
	}
	if err := opened.View(func(*bolt.Tx) error { return nil }); err != nil {
		t.Errorf("read healthy shard: %v", err)
	}
	if err := opened.Close(); err != nil {
		t.Fatalf("close healthy shard: %v", err)
	}
	assertSameShardFile(t, path, originalInfo)
	if attempts != 1 {
		t.Errorf("shard open attempts = %d, want 1", attempts)
	}
	assertShardFileBytes(t, path, original)
	assertShardFileBytes(t, path+quarantineSuffix, archive)
}

func TestShardStartupRefusesOperationalOpenFailures(t *testing.T) {
	unknown := errors.New("unrecognized open failure")
	tests := []struct {
		name  string
		err   error
		cause error
	}{
		{name: "timeout", err: boltErrors.ErrTimeout, cause: boltErrors.ErrTimeout},
		{
			name:  "wrapped timeout",
			err:   fmt.Errorf("lock: %w", boltErrors.ErrTimeout),
			cause: boltErrors.ErrTimeout,
		},
		{
			name:  "wrapped checksum",
			err:   fmt.Errorf("open metadata: %w", boltErrors.ErrChecksum),
			cause: boltErrors.ErrChecksum,
		},
		{
			name:  "checksum and timeout",
			err:   errors.Join(boltErrors.ErrChecksum, boltErrors.ErrTimeout),
			cause: boltErrors.ErrTimeout,
		},
		{name: "permission", err: os.ErrPermission, cause: os.ErrPermission},
		{name: "disk full", err: syscall.ENOSPC, cause: syscall.ENOSPC},
		{name: "read failure", err: syscall.EIO, cause: syscall.EIO},
		{
			name:  "unsupported version",
			err:   boltErrors.ErrVersionMismatch,
			cause: boltErrors.ErrVersionMismatch,
		},
		{
			name:  "invalid mapping",
			err:   boltErrors.ErrInvalidMapping,
			cause: boltErrors.ErrInvalidMapping,
		},
		{name: "invalid database", err: boltErrors.ErrInvalid, cause: boltErrors.ErrInvalid},
		{name: "unknown", err: unknown, cause: unknown},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assertShardStartupRefuses(t, test.err, test.cause)
		})
	}
}

func assertShardStartupRefuses(t *testing.T, failure, cause error) {
	t.Helper()
	dir := t.TempDir()
	initial, err := openEngine(dir, 0)
	if err != nil {
		t.Fatalf("create vault: %v", err)
	}
	if err := initial.Close(); err != nil {
		t.Fatalf("close vault: %v", err)
	}
	path := shardPath(dir, 1)
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read shard: %v", err)
	}
	originalInfo, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat shard: %v", err)
	}
	archive := []byte("previous quarantine evidence")
	if err := os.WriteFile(path+quarantineSuffix, archive, 0o600); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	realOpen := openBolt
	var earlier *bolt.DB
	attempts := 0
	swapOpenBolt(t, func(name string, mode os.FileMode, options *bolt.Options) (*bolt.DB, error) {
		if name == path {
			attempts++
			return nil, failure
		}
		database, openErr := realOpen(name, mode, options)
		if name == shardPath(dir, 0) {
			earlier = database
		}
		return database, openErr
	})
	opened, err := openEngine(dir, 0)
	if opened != nil {
		_ = opened.Close()
		t.Error("startup accepted an open failure")
	}
	if !errors.Is(err, cause) {
		t.Errorf("startup error = %v, want %v", err, cause)
	}
	if attempts != 1 {
		t.Errorf("shard open attempts = %d, want 1", attempts)
	}
	if earlier == nil {
		t.Error("earlier shard did not open")
	} else if err := earlier.View(func(*bolt.Tx) error { return nil }); !errors.Is(err, boltErrors.ErrDatabaseNotOpen) {
		t.Errorf("earlier shard remains open: %v", err)
	}
	assertSameShardFile(t, path, originalInfo)
	assertShardFileBytes(t, path, original)
	assertShardFileBytes(t, path+quarantineSuffix, archive)
}

func TestShardStartupTimeoutWithoutArchivePreservesFile(t *testing.T) {
	dir := t.TempDir()
	initial, err := openEngine(dir, 0)
	if err != nil {
		t.Fatalf("create vault: %v", err)
	}
	if err := initial.Close(); err != nil {
		t.Fatalf("close vault: %v", err)
	}
	path := shardPath(dir, 1)
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read shard: %v", err)
	}
	originalInfo, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat shard: %v", err)
	}
	realOpen := openBolt
	attempts := 0
	swapOpenBolt(t, func(name string, mode os.FileMode, options *bolt.Options) (*bolt.DB, error) {
		if name == path {
			attempts++
			return nil, boltErrors.ErrTimeout
		}
		return realOpen(name, mode, options)
	})
	opened, err := openEngine(dir, 0)
	if opened != nil {
		_ = opened.Close()
		t.Error("startup accepted a timeout")
	}
	if !errors.Is(err, boltErrors.ErrTimeout) {
		t.Errorf("startup error = %v, want timeout", err)
	}
	if attempts != 1 {
		t.Errorf("shard open attempts = %d, want 1", attempts)
	}
	assertSameShardFile(t, path, originalInfo)
	assertShardFileBytes(t, path, original)
	if _, err := os.Lstat(path + quarantineSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("unexpected quarantine archive: %v", err)
	}
}

func TestShardQuarantinePreservesChecksumCorruption(t *testing.T) {
	path := filepath.Join(t.TempDir(), "000000.vlt")
	original := checksumDamagedShard(t, path, false)
	damaged, err := bolt.Open(path, 0o600, openTimeoutOptions())
	if damaged != nil {
		_ = damaged.Close()
		t.Fatal("checksum damage was accepted by bbolt")
	}
	if !errors.Is(err, boltErrors.ErrChecksum) {
		t.Fatalf("damaged shard error = %v, want checksum error", err)
	}

	replacement, err := openOrQuarantineShard(path, 0)
	if err != nil {
		t.Fatalf("open replacement shard: %v", err)
	}
	if err := replacement.Close(); err != nil {
		t.Fatalf("close replacement: %v", err)
	}
	assertShardFileBytes(t, path+quarantineSuffix, original)
	reopened, err := bolt.Open(path, 0o600, openTimeoutOptions())
	if err != nil {
		t.Fatalf("reopen replacement shard: %v", err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatalf("close reopened shard: %v", err)
	}
}

func TestShardQuarantinePreservesExistingArchive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "000000.vlt")
	original := checksumDamagedShard(t, path, false)
	archive := []byte("previous quarantine evidence")
	if err := os.WriteFile(path+quarantineSuffix, archive, 0o600); err != nil {
		t.Fatalf("write archive: %v", err)
	}

	realOpen := openBolt
	attempts := 0
	swapOpenBolt(t, func(name string, mode os.FileMode, options *bolt.Options) (*bolt.DB, error) {
		attempts++
		return realOpen(name, mode, options)
	})
	opened, err := openOrQuarantineShard(path, 0)
	if opened != nil {
		_ = opened.Close()
		t.Error("startup replaced a shard with an existing archive")
	}
	if !errors.Is(err, os.ErrExist) {
		t.Errorf("quarantine error = %v, want existing archive error", err)
	}
	if attempts != 1 {
		t.Errorf("shard open attempts = %d, want 1", attempts)
	}
	assertShardFileBytes(t, path, original)
	assertShardFileBytes(t, path+quarantineSuffix, archive)
}

func TestShardQuarantinePreservesMixedMetadataEvidence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "000000.vlt")
	original := checksumDamagedShard(t, path, true)
	damaged, err := bolt.Open(path, 0o600, openTimeoutOptions())
	if damaged != nil {
		_ = damaged.Close()
		t.Fatal("mixed metadata was accepted by bbolt")
	}
	if err != boltErrors.ErrChecksum {
		t.Fatalf("mixed metadata error = %v, want exact checksum error", err)
	}
	opened, err := openOrQuarantineShard(path, 0)
	if err != nil {
		t.Fatalf("open replacement: %v", err)
	}
	if err := opened.Close(); err != nil {
		t.Fatalf("close replacement: %v", err)
	}
	assertShardFileBytes(t, path+quarantineSuffix, original)
}

func TestShardQuarantineRefusesMissingSource(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.vlt")
	attempts := 0
	swapOpenBolt(t, func(string, os.FileMode, *bolt.Options) (*bolt.DB, error) {
		attempts++
		return nil, boltErrors.ErrChecksum
	})
	opened, err := openOrQuarantineShard(path, 0)
	if opened != nil {
		_ = opened.Close()
		t.Error("startup accepted a missing source")
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("quarantine error = %v, want missing source error", err)
	}
	if attempts != 1 {
		t.Errorf("shard open attempts = %d, want 1", attempts)
	}
	if _, err := os.Lstat(path + quarantineSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("unexpected quarantine archive: %v", err)
	}
}

func TestShardQuarantinePreservesArchivePathKinds(t *testing.T) {
	tests := []struct {
		name   string
		occupy func(string) error
		check  func(*testing.T, string)
	}{
		{
			name:   "directory",
			occupy: func(path string) error { return os.Mkdir(path, 0o700) },
			check: func(t *testing.T, path string) {
				info, err := os.Lstat(path)
				if err != nil || !info.IsDir() {
					t.Errorf("archive directory = %v, %v", info, err)
				}
			},
		},
		{
			name:   "dangling symlink",
			occupy: func(path string) error { return os.Symlink("missing-target", path) },
			check: func(t *testing.T, path string) {
				target, err := os.Readlink(path)
				if err != nil || target != "missing-target" {
					t.Errorf("archive symlink = %q, %v", target, err)
				}
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "000000.vlt")
			original := checksumDamagedShard(t, path, false)
			if err := test.occupy(path + quarantineSuffix); err != nil {
				t.Fatalf("occupy archive path: %v", err)
			}
			assertOccupiedArchiveRefuses(t, path, original)
			test.check(t, path+quarantineSuffix)
		})
	}
}

func assertOccupiedArchiveRefuses(t *testing.T, path string, original []byte) {
	t.Helper()
	attempts := 0
	realOpen := openBolt
	swapOpenBolt(t, func(name string, mode os.FileMode, options *bolt.Options) (*bolt.DB, error) {
		attempts++
		return realOpen(name, mode, options)
	})
	opened, err := openOrQuarantineShard(path, 0)
	if opened != nil {
		_ = opened.Close()
		t.Error("startup replaced a shard with an occupied archive path")
	}
	if !errors.Is(err, os.ErrExist) {
		t.Errorf("quarantine error = %v, want existing archive error", err)
	}
	if attempts != 1 {
		t.Errorf("shard open attempts = %d, want 1", attempts)
	}
	assertShardFileBytes(t, path, original)
}

func TestShardQuarantineRetainsArchiveWhenReplacementOpenFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "000000.vlt")
	original := checksumDamagedShard(t, path, false)
	failure := errors.New("replacement open failure")
	realOpen := openBolt
	attempts := 0
	swapOpenBolt(t, func(name string, mode os.FileMode, options *bolt.Options) (*bolt.DB, error) {
		attempts++
		if attempts == 2 {
			return nil, failure
		}
		return realOpen(name, mode, options)
	})
	opened, err := openOrQuarantineShard(path, 0)
	if opened != nil {
		_ = opened.Close()
		t.Error("replacement open failure was ignored")
	}
	if !errors.Is(err, failure) {
		t.Errorf("replacement error = %v, want %v", err, failure)
	}
	if attempts != 2 {
		t.Errorf("shard open attempts = %d, want 2", attempts)
	}
	assertShardFileBytes(t, path+quarantineSuffix, original)
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("replacement path = %v, want absent", err)
	}
}

func checksumDamagedShard(t *testing.T, path string, mixedVersion bool) []byte {
	t.Helper()
	database, err := bolt.Open(path, 0o600, openTimeoutOptions())
	if err != nil {
		t.Fatalf("create shard: %v", err)
	}
	if err := database.Close(); err != nil {
		t.Fatalf("close shard: %v", err)
	}
	return damageShardMetadata(t, path, mixedVersion)
}

func damageShardChecksums(t *testing.T, path string) {
	t.Helper()
	damageShardMetadata(t, path, false)
}

func damageShardMetadata(t *testing.T, path string, mixedVersion bool) []byte {
	t.Helper()
	pageSize := os.Getpagesize()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read shard: %v", err)
	}
	data[16+56] ^= 0x80
	if mixedVersion {
		data[pageSize+16+4] ^= 0x80
	} else {
		data[pageSize+16+56] ^= 0x80
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("damage metadata: %v", err)
	}
	return data
}

func assertSameShardFile(t *testing.T, path string, original os.FileInfo) {
	t.Helper()
	current, err := os.Stat(path)
	if err != nil {
		t.Errorf("stat shard: %v", err)
		return
	}
	if !os.SameFile(original, current) {
		t.Error("shard file was replaced")
	}
}

func assertShardFileBytes(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Errorf("read %s: %v", path, err)
		return
	}
	if !bytes.Equal(got, want) {
		t.Errorf("file %s changed", path)
	}
}

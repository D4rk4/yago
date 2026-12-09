package shardvault

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
	"golang.org/x/sys/unix"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestWordFilterSparseInvalidHeaderIsRejected(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "filter")
	shard := filepath.Join(root, "shard")
	for _, name := range []string{path, shard} {
		file, err := os.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := file.Truncate(16 << 20); err != nil {
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if filter, err := readWordFilterFile(
		path,
		wordFilterIdentity{hasGeneration: true},
	); err == nil ||
		filter != nil {
		t.Fatalf("invalid sparse sidecar accepted: %v, %v", filter, err)
	}
}

func TestWordFilterSidecarWriteDoesNotFollowSymlink(t *testing.T) {
	root := t.TempDir()
	directory := filepath.Join(root, "vault")
	e := newRestartFilterEngine(t, directory)
	buildRestartFilters(t, e)
	target := filepath.Join(root, "operator-file")
	if err := os.WriteFile(target, []byte("preserve"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := shardPath(directory, 0) + wordFilterFileSuffix
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	closeRestartEngine(t, e)
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "preserve" {
		t.Fatalf("symlink target = %q, %v", data, err)
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Fatalf("sidecar = %v, %v", info, err)
	}
	reopened := openRestartFilterEngine(
		t,
		directory,
		nil,
		WithWordFilter(testBucket, testWordWidth),
	)
	defer closeRestartEngine(t, reopened)
	assertRestartState(t, reopened, nil)
}

func TestWordFilterSidecarUnsafeFilesRebuild(t *testing.T) {
	for _, name := range []string{"symlink", "fifo", "directory", "oversized"} {
		t.Run(name, func(t *testing.T) {
			testUnsafeWordFilterSidecar(t, name)
		})
	}
}

func testUnsafeWordFilterSidecar(t *testing.T, name string) {
	t.Helper()
	directory := filepath.Join(t.TempDir(), "vault")
	e := newRestartFilterEngine(t, directory)
	word, url := restartWordForShard(e, 0, 0)
	putWord(t, e, word, url)
	buildRestartFilters(t, e)
	closeRestartEngine(t, e)
	path := shardPath(directory, 0) + wordFilterFileSuffix
	removeRestartFile(t, path)
	createUnsafeWordFilterSidecar(t, name, path, shardPath(directory, 0))
	timedRead := make(chan error, 1)
	go func() {
		_, err := readWordFilterFile(path, wordFilterIdentity{hasGeneration: true})
		timedRead <- err
	}()
	select {
	case err := <-timedRead:
		if err == nil {
			t.Fatal("unsafe sidecar was accepted")
		}
	case <-time.After(time.Second):
		t.Fatal("unsafe sidecar blocked")
	}
	var output bytes.Buffer
	reopened := openRestartFilterEngine(
		t,
		directory,
		&output,
		WithWordFilter(testBucket, testWordWidth),
	)
	defer closeRestartEngine(t, reopened)
	assertRestartState(t, reopened, map[int]bool{0: true})
	assertRestartWarning(t, output.Bytes(), wordFilterRestoreFailure, true)
	if reopened.canSkipShard(0, testBucket, vault.Key(word)) ||
		scanWord(t, reopened, word) != 1 {
		t.Fatal("unsafe sidecar hid a stored term")
	}
}

func createUnsafeWordFilterSidecar(t *testing.T, name, path, shard string) {
	t.Helper()
	switch name {
	case "symlink":
		if err := os.Symlink(shard, path); err != nil {
			t.Fatal(err)
		}
	case "fifo":
		if err := unix.Mkfifo(path, 0o600); err != nil {
			t.Fatal(err)
		}
	case "directory":
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	case "oversized":
		info, err := os.Stat(shard)
		if err != nil {
			t.Fatal(err)
		}
		file, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := file.Truncate(
			info.Size() + wordFilterFileHeaderSize + wordFilterFileTrailerSize + 1,
		); err != nil {
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWordFilterSidecarReadFailures(t *testing.T) {
	path := filepath.Join(t.TempDir(), "filter")
	identity := wordFilterIdentity{hasGeneration: true}
	if _, err := readWordFilterFile(path, identity); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing sidecar = %v", err)
	}
	data := encodeWordFilterFile(identity, &wordFilter{})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readWordFilterFile(path, identity); err != nil {
		t.Fatalf("valid sidecar = %v", err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := readWordFilterContents(file, identity); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("closed sidecar = %v", err)
	}
}

type failingWordFilterWriter struct {
	writeErr error
	closeErr error
}

func (writer *failingWordFilterWriter) Write(data []byte) (int, error) {
	if writer.writeErr != nil {
		return 0, writer.writeErr
	}
	return len(data), nil
}

func (writer *failingWordFilterWriter) Close() error { return writer.closeErr }

func TestWordFilterSidecarPartialIO(t *testing.T) {
	data := []byte("valid")
	writeErr, closeErr := errors.New("write failed"), errors.New("close failed")
	if err := writeWordFilterContents(
		&failingWordFilterWriter{writeErr: writeErr, closeErr: closeErr},
		data,
	); !errors.Is(err, writeErr) ||
		!errors.Is(err, closeErr) {
		t.Fatalf("write and close errors = %v", err)
	}
	if err := writeWordFilterContents(&failingWordFilterWriter{}, data); err != nil {
		t.Fatal(err)
	}
}

func TestWordFilterSidecarWriteFailures(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "filter")
	original := removeWordFilterFile
	removeWordFilterFile = func(string) error { return os.ErrPermission }
	if err := writeWordFilterSidecar(
		path,
		[]byte("value"),
		0o600,
	); !errors.Is(
		err,
		os.ErrPermission,
	) {
		t.Fatalf("remove failure = %v", err)
	}
	removeWordFilterFile = original
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "held"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeWordFilterSidecar(path, []byte("value"), 0o600); err == nil {
		t.Fatal("nonempty directory was accepted")
	}
	removeWordFilterFile = func(string) error { return os.ErrNotExist }
	if err := writeWordFilterSidecar(path, []byte("value"), 0o600); err == nil {
		t.Fatal("exclusive create accepted an existing path")
	}
	removeWordFilterFile = original
}

func TestWordFilterShardDirectoryPermissions(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permissions")
	}
	for _, test := range []struct {
		name     string
		mode     os.FileMode
		existing bool
	}{
		{name: "read-only with sidecar", mode: 0o500, existing: true},
		{name: "write-only without sidecar", mode: 0o300},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := filepath.Join(t.TempDir(), "vault")
			e := newRestartFilterEngine(t, directory)
			buildRestartFilters(t, e)
			closeRestartEngine(t, e)
			path := shardPath(directory, 0)
			if !test.existing {
				removeRestartFile(t, path+wordFilterFileSuffix)
			}
			if err := os.Chmod(filepath.Dir(path), test.mode); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(filepath.Dir(path), 0o750) })
			var output bytes.Buffer
			reopened := openRestartFilterEngine(
				t,
				directory,
				&output,
				WithWordFilter(testBucket, testWordWidth),
			)
			if reopened.wordFilters[0].degraded == test.existing {
				t.Fatalf("shard degraded = %t", reopened.wordFilters[0].degraded)
			}
			assertRestartWarning(t, output.Bytes(), wordFilterRestoreFailure, test.existing)
			closeShards(reopened.shards)
		})
	}
}

func TestWordFilterAllCheckpointsPrecedeSaves(t *testing.T) {
	databases := []*bolt.DB{{}, {}, {}}
	checkpointFailure := errors.New("checkpoint failed")
	closeFailure := errors.New("close failed")
	checkpoints := 0
	closed := 0
	var saved []int
	err := closeShardDatabases(databases, true, shardShutdownOperations{
		checkpoint: func(_ int, database *bolt.DB) (bool, error) {
			checkpoints++
			if database == databases[1] {
				return true, checkpointFailure
			}
			return true, nil
		},
		sync: func(*bolt.DB) error { return nil },
		saveWordFilter: func(shard int, _ *bolt.DB) {
			if checkpoints != len(databases) {
				t.Fatal("save preceded a checkpoint")
			}
			saved = append(saved, shard)
		},
		close: func(database *bolt.DB) error {
			closed++
			if database == databases[2] {
				return closeFailure
			}
			return nil
		},
	})
	if !errors.Is(err, checkpointFailure) || !errors.Is(err, closeFailure) ||
		closed != len(databases) || len(saved) != 2 || saved[0] != 0 || saved[1] != 2 {
		t.Fatalf("close = %v, saved = %v, closed = %d", err, saved, closed)
	}
}

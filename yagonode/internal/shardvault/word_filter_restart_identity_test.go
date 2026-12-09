package shardvault

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
	boltErrors "go.etcd.io/bbolt/errors"
)

func TestWordFilterIdentityFailuresRefuseSaveAndRestore(t *testing.T) {
	tests := []struct {
		name       string
		breakShard func(*testing.T, *engine, string)
	}{
		{
			name: "negative word width",
			breakShard: func(_ *testing.T, e *engine, _ string) {
				e.wordFilterWidth = -1
			},
		},
		{
			name: "missing shard path",
			breakShard: func(t *testing.T, _ *engine, path string) {
				t.Helper()
				if err := os.Rename(path, path+".moved"); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			directory := filepath.Join(t.TempDir(), "vault")
			e := newRestartFilterEngine(t, directory)
			buildRestartFilters(t, e)
			path := shardPath(directory, 0)
			e.saveWordFilter(0, e.shards[0])
			test.breakShard(t, e, path)
			var output bytes.Buffer
			progress := startupProgress{
				logger: slog.New(slog.NewJSONHandler(&output, nil)),
				clock:  time.Now,
			}
			if restored, err := e.restoreWordFilter(0, progress); err != nil || restored != nil {
				t.Fatalf("filter restored without shard identity: %v", err)
			}
			assertRestartWarning(t, output.Bytes(), wordFilterRestoreFailure, true)
			assertNoRestartFile(t, directory, 0)
			previous := slog.Default()
			output.Reset()
			slog.SetDefault(progress.logger)
			e.saveWordFilter(0, e.shards[0])
			slog.SetDefault(previous)
			assertRestartWarning(t, output.Bytes(), wordFilterSaveFailure, true)
			assertNoRestartFile(t, directory, 0)
			closeShards(e.shards)
		})
	}
}

func TestWordFilterTransactionRejectsNegativeID(t *testing.T) {
	if transaction, err := wordFilterTransaction(42); err != nil || transaction != 42 {
		t.Fatalf("valid transaction = %d, %v", transaction, err)
	}
	if _, err := wordFilterTransaction(-1); err == nil {
		t.Fatal("negative transaction was accepted")
	}
}

func TestWordFilterConsumptionFailureRefusesStartupAndClosesShards(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "vault")
	e := newRestartFilterEngine(t, directory)
	buildRestartFilters(t, e)
	closeRestartEngine(t, e)
	path := shardPath(directory, 0) + wordFilterFileSuffix
	originalUpdate, originalOpen := updateWordFilterGeneration, openBolt
	updateWordFilterGeneration = func(*bolt.DB, func(*bolt.Tx) error) error {
		return os.ErrPermission
	}
	var opened []*bolt.DB
	openBolt = func(name string, mode os.FileMode, options *bolt.Options) (*bolt.DB, error) {
		database, err := originalOpen(name, mode, options)
		if err == nil {
			opened = append(opened, database)
		}
		return database, err
	}
	t.Cleanup(func() { updateWordFilterGeneration, openBolt = originalUpdate, originalOpen })
	var output bytes.Buffer
	progress := startupProgress{
		logger: slog.New(slog.NewJSONHandler(&output, nil)),
		clock:  time.Now,
	}
	reopened, err := openEngineWithStartupProgress(
		directory, 1<<20, progress, WithWordFilter(testBucket, testWordWidth),
	)
	if reopened != nil {
		closeShards(reopened.shards)
		t.Fatal("startup accepted an unconsumed generation")
	}
	var consumption *WordFilterConsumptionError
	if !errors.As(err, &consumption) || !errors.Is(err, os.ErrPermission) ||
		consumption.Shard != 1 || consumption.Path != path || !strings.Contains(err.Error(), path) {
		t.Fatalf("consumption error = %v", err)
	}
	assertRestartWarning(t, output.Bytes(), wordFilterRestoreFailure, true)
	assertClosedRestartShards(t, opened)
	for shard := range minShards {
		if _, err := os.Stat(shardPath(directory, shard) + wordFilterFileSuffix); err != nil {
			t.Fatalf("untouched sidecar %d changed: %v", shard, err)
		}
	}
}

func assertClosedRestartShards(t *testing.T, opened []*bolt.DB) {
	t.Helper()
	if len(opened) != minShards {
		t.Fatalf("opened %d shards, want %d", len(opened), minShards)
	}
	for shard, database := range opened {
		if err := database.View(
			func(*bolt.Tx) error { return nil },
		); !errors.Is(
			err,
			boltErrors.ErrDatabaseNotOpen,
		) {
			t.Fatalf("shard %d remained open: %v", shard, err)
		}
	}
}

func TestWordFilterRemovalNotFoundAfterReadStillRestores(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "vault")
	e := newRestartFilterEngine(t, directory)
	buildRestartFilters(t, e)
	closeRestartEngine(t, e)
	original := removeWordFilterFile
	removeWordFilterFile = func(path string) error {
		if path == shardPath(directory, 0)+wordFilterFileSuffix {
			if err := original(path); err != nil {
				return err
			}
			return os.ErrNotExist
		}
		return original(path)
	}
	t.Cleanup(func() { removeWordFilterFile = original })
	var output bytes.Buffer
	reopened := openRestartFilterEngine(
		t, directory, &output, WithWordFilter(testBucket, testWordWidth),
	)
	removeWordFilterFile = original
	defer closeRestartEngine(t, reopened)
	assertRestartState(t, reopened, nil)
	assertRestartWarning(t, output.Bytes(), wordFilterRestoreFailure, false)
}

func TestWordFilterSaveFollowsSuccessfulCheckpoint(t *testing.T) {
	database := &bolt.DB{}
	failure := errors.New("checkpoint refused")
	for _, test := range []struct {
		name       string
		checkpoint error
		wantSave   bool
	}{
		{name: "successful", wantSave: true},
		{name: "failed", checkpoint: failure},
	} {
		t.Run(test.name, func(t *testing.T) {
			saved := false
			err := closeShardDatabases([]*bolt.DB{database}, false, shardShutdownOperations{
				checkpoint: func(int, *bolt.DB) (bool, error) { return true, test.checkpoint },
				saveWordFilter: func(shard int, got *bolt.DB) {
					if shard != 0 || got != database {
						t.Fatal("save received wrong shard")
					}
					saved = true
				},
				close: func(*bolt.DB) error { return nil },
			})
			if saved != test.wantSave || !errors.Is(err, test.checkpoint) {
				t.Fatalf("save = %t, close error = %v", saved, err)
			}
		})
	}
}

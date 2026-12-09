package shardvault

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	bolt "go.etcd.io/bbolt"
	boltErrors "go.etcd.io/bbolt/errors"
)

func observeClosedShardRecoveryWrites(t *testing.T, suffix string) *[]int64 {
	t.Helper()
	observed := &[]int64{}
	saved := closeDB
	closeDB = func(database *bolt.DB) error {
		path := database.Path()
		if err := saved(database); err != nil || !strings.HasSuffix(path, suffix) {
			return err
		}
		observer, err := bolt.Open(path, 0o600, freelistObservationOptions())
		if err != nil {
			return fmt.Errorf("open observed shard: %w", err)
		}
		statistics := observer.Stats()
		*observed = append(*observed, statistics.TxStats.GetWrite())
		return observer.Close()
	}
	t.Cleanup(func() { closeDB = saved })
	return observed
}

func assertClosedShardsHaveFreelist(t *testing.T, observed []int64) {
	t.Helper()
	if len(observed) == 0 {
		t.Fatal("no closed shard was observed")
	}
	for index, writes := range observed {
		if writes != 0 {
			t.Fatalf("closed shard %d recovery writes = %d, want 0", index, writes)
		}
	}
}

func TestShardMappingExtensionPersistsFreelistBeforeReopen(t *testing.T) {
	e := openTestEngine(t)
	writeRecords(t, e, 200)
	e.shards[0].NoSync = true
	observed := observeClosedShardRecoveryWrites(t, shardPath(e.dir, 0))
	if err := e.extendShardMapping(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	assertClosedShardsHaveFreelist(t, *observed)
	if !e.shards[0].NoSync {
		t.Fatal("reopened shard lost the deferred sync mode")
	}
}

func TestCompactionTargetPersistsFreelist(t *testing.T) {
	observed := observeClosedShardRecoveryWrites(t, compactingSuffix)
	tmp := filepath.Join(t.TempDir(), "x"+compactingSuffix)
	if err := compactInto(context.Background(), newSourceShard(t), tmp); err != nil {
		t.Fatal(err)
	}
	assertClosedShardsHaveFreelist(t, *observed)
}

func TestSplitTargetPersistsFreelist(t *testing.T) {
	e := openTestEngine(t)
	writeRecords(t, e, 3000)
	observed := observeClosedShardRecoveryWrites(t, splittingSuffix)
	if moved, err := e.SplitStep(context.Background()); err != nil || !moved {
		t.Fatalf("split = %v, %v", moved, err)
	}
	assertClosedShardsHaveFreelist(t, *observed)
}

func TestCopiedShardCheckpointFailureClosesTarget(t *testing.T) {
	database := newClosedShard(t)
	if err := closeCopiedShard(database); !errors.Is(err, boltErrors.ErrDatabaseNotOpen) {
		t.Fatalf("copied shard checkpoint failure = %v", err)
	}
}

func TestShardReopenCheckpointFailureIsLogged(t *testing.T) {
	for _, test := range []struct {
		name     string
		database func(*testing.T) *bolt.DB
		warned   bool
	}{
		{name: "open shard", database: newSourceShard},
		{name: "closed shard", database: newClosedShard, warned: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var output bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
			checkpointShardBeforeReopen(3, test.database(t))
			slog.SetDefault(previous)
			found := false
			for _, record := range decodeStartupRecords(t, output.Bytes()) {
				if record["msg"] != shardReopenCheckpointFailure {
					continue
				}
				found = true
				if record["level"] != "WARN" || record["shard"] != float64(3) {
					t.Fatalf("reopen checkpoint record = %#v", record)
				}
			}
			if found != test.warned {
				t.Fatalf("reopen checkpoint warning = %t, want %t", found, test.warned)
			}
		})
	}
}

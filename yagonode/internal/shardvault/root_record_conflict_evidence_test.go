package shardvault

import (
	"bytes"
	"context"
	"path/filepath"
	"slices"
	"testing"

	bolt "go.etcd.io/bbolt"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestRootRecordConflictStaysAsideAfterLiveRowDeletion(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "vault")
	initial, err := openEngine(directory, 1<<20)
	if err != nil {
		t.Fatalf("open fixture engine: %v", err)
	}
	key := []byte("pppppppppppppppppppppppp")
	live := encodeValue(rootRecordFixturePayload("valid-live1"))
	stale := encodeValue(rootRecordFixturePayload("valid-stale"))
	putStoredFixture(t, initial, key, live)
	putRootRecordQuarantine(t, initial.shards[0], rootRecord{key: key, stored: stale})
	closeShards(initial.shards)

	recovered := openConflictRecoveryEngine(t, directory)
	assertStoredFixture(t, recovered, key, live)
	assertQuarantinedKeys(t, recovered)
	assertRootRecordConflictKeys(t, recovered, key)
	deleteStoredFixture(t, recovered, key)
	closeShards(recovered.shards)

	reopened := openConflictRecoveryEngine(t, directory)
	t.Cleanup(func() { closeShards(reopened.shards) })
	assertAbsentStoredFixture(t, reopened, testBucket, key)
	assertQuarantinedKeys(t, reopened)
	assertRootRecordConflictKeys(t, reopened, key)
}

func TestRootRecordConflictSetAsideFailureKeepsQuarantine(t *testing.T) {
	tests := []struct {
		name      string
		configure func(*testing.T)
	}{
		{"quarantine", func(t *testing.T) {
			swapCreateRootRecordQuarantine(t, func(*bolt.Tx, []byte) (*bolt.Bucket, error) {
				return nil, errCov
			})
		}},
		{"conflicts", func(t *testing.T) {
			real := createRootRecordConflicts
			createRootRecordConflicts = func(*bolt.Tx, []byte) (*bolt.Bucket, error) {
				return nil, errCov
			}
			t.Cleanup(func() { createRootRecordConflicts = real })
		}},
		{"store", func(t *testing.T) {
			real := storeRootRecordConflict
			storeRootRecordConflict = func(*bolt.Bucket, []byte, []byte) error { return errCov }
			t.Cleanup(func() { storeRootRecordConflict = real })
		}},
		{"release", func(t *testing.T) {
			swapDeleteRootRecordQuarantine(t, func(*bolt.Bucket, []byte) error { return errCov })
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			engine, key, live := conflictingRootRecordEngine(t)
			test.configure(t)
			err := engine.recoverRootRecordsLocked(context.Background(), discardLogger())
			assertErrorContains(t, err, "set aside shard 1 root record conflicts")
			assertStoredFixture(t, engine, key, live)
			assertQuarantinedKeys(t, engine, key)
			assertRootRecordConflictKeys(t, engine)
		})
	}
}

func TestRootRecordConflictSetAsideRetriesSyncFailure(t *testing.T) {
	engine, key, live := conflictingRootRecordEngine(t)
	engine.shards[0].NoSync = true
	realSync := syncDB
	var syncs int
	syncDB = func(database *bolt.DB) error {
		syncs++
		if syncs == 2 {
			return errCov
		}

		return realSync(database)
	}
	t.Cleanup(func() { syncDB = realSync })
	err := engine.recoverRootRecordsLocked(context.Background(), discardLogger())
	assertErrorContains(t, err, "set aside shard 1 root record conflicts")
	if err := engine.recoverRootRecordsLocked(
		context.Background(),
		discardLogger(),
	); err != nil {
		t.Fatalf("retry conflict set aside: %v", err)
	}
	assertStoredFixture(t, engine, key, live)
	assertQuarantinedKeys(t, engine)
	assertRootRecordConflictKeys(t, engine, key)
}

func openConflictRecoveryEngine(t *testing.T, directory string) *engine {
	t.Helper()
	recovered, err := openEngine(
		directory,
		1<<20,
		WithRootRecordRecovery(testBucket, func(_ vault.Key, raw []byte) bool {
			return bytes.HasPrefix(raw, []byte("valid-"))
		}),
	)
	if err != nil {
		t.Fatalf("open recovery engine: %v", err)
	}

	return recovered
}

func conflictingRootRecordEngine(t *testing.T) (*engine, []byte, []byte) {
	t.Helper()
	database := newSourceShard(t)
	engine := rootRecoveryEngine([]*bolt.DB{database}, func(vault.Key, []byte) bool { return true })
	key := []byte("qqqqqqqqqqqqqqqqqqqqqqqq")
	live := encodeValue(rootRecordFixturePayload("valid-live2"))
	putStoredFixture(t, engine, key, live)
	putRootRecordQuarantine(t, database, rootRecord{
		key:    key,
		stored: encodeValue(rootRecordFixturePayload("valid-stale")),
	})

	return engine, key, live
}

func deleteStoredFixture(t *testing.T, engine *engine, key vault.Key) {
	t.Helper()
	if err := engine.shards[engine.route(testBucket, key)].Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte(testBucket)).Delete(key)
	}); err != nil {
		t.Fatalf("delete stored fixture: %v", err)
	}
}

func assertRootRecordConflictKeys(t *testing.T, engine *engine, want ...[]byte) {
	t.Helper()
	got := make([]string, 0)
	for _, database := range engine.shards {
		if err := database.View(func(tx *bolt.Tx) error {
			conflicts := tx.Bucket([]byte(rootRecordConflictBucket))
			if conflicts == nil {
				return nil
			}

			return conflicts.ForEach(func(identity, envelope []byte) error {
				record, err := decodeRootRecordEnvelope(identity, envelope)
				got = append(got, string(record.key))

				return err
			})
		}); err != nil {
			t.Fatalf("read root record conflicts: %v", err)
		}
	}
	wantStrings := make([]string, len(want))
	for index := range want {
		wantStrings[index] = string(want[index])
	}
	slices.Sort(got)
	slices.Sort(wantStrings)
	if !slices.Equal(got, wantStrings) {
		t.Fatalf("root record conflict keys = %q, want %q", got, wantStrings)
	}
}

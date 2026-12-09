package shardvault

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cespare/xxhash/v2"
	bolt "go.etcd.io/bbolt"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestWordFilterGenerationPreventsInPlaceRollbackCollision(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "vault")
	initial := newRestartFilterEngine(t, directory)
	closeRestartEngine(t, initial)
	backup := make([][]byte, minShards)
	for shard := range minShards {
		var err error
		backup[shard], err = os.ReadFile(shardPath(directory, shard))
		if err != nil {
			t.Fatal(err)
		}
	}
	current := openRestartFilterEngine(t, directory, nil, WithWordFilter(testBucket, testWordWidth))
	word, url := restartWordForShard(current, 0, 0)
	putWord(t, current, word, url)
	buildRestartFilters(t, current)
	closeRestartEngine(t, current)
	path := shardPath(directory, 0)
	stored, stale := savedRestartFilter(t, current, path)
	for shard := range minShards {
		if err := os.WriteFile(shardPath(directory, shard), backup[shard], 0o600); err != nil {
			t.Fatal(err)
		}
	}
	older := openRestartFilterEngine(t, directory, nil)
	var other, otherURL string
	for candidate := 1000; ; candidate += 1000 {
		other, otherURL = restartWordForShard(older, 0, candidate)
		if !stale.mayContain(xxhash.Sum64String(other)) {
			break
		}
	}
	putWord(t, older, other, otherURL)
	for shardTransactionIdentity(t, older.shards[0])+1 < int(stored.transaction) {
		if err := older.shards[0].Update(func(*bolt.Tx) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	closeRestartEngine(t, older)
	modified := time.Unix(0, stored.modified)
	if err := os.Chtimes(path, modified, modified); err != nil {
		t.Fatal(err)
	}
	inspected := openRestartFilterEngine(t, directory, nil)
	identity, err := inspected.wordFilterIdentity(path, inspected.shards[0])
	if err != nil || identity.device != stored.device || identity.inode != stored.inode ||
		identity.transaction != stored.transaction || identity.modified != stored.modified || identity.hasGeneration {
		t.Fatalf("rollback identity = %+v, saved = %+v, error %v", identity, stored, err)
	}
	closeShards(inspected.shards)
	reopened := openRestartFilterEngine(
		t,
		directory,
		nil,
		WithWordFilter(testBucket, testWordWidth),
	)
	defer closeRestartEngine(t, reopened)
	if !reopened.wordFilters[0].degraded ||
		reopened.canSkipShard(0, testBucket, vault.Key(other)) ||
		scanWord(t, reopened, other) != 1 {
		t.Fatal("rollback accepted a stale filter or missed the restored term")
	}
}

func savedRestartFilter(t *testing.T, e *engine, path string) (wordFilterIdentity, *wordFilter) {
	t.Helper()
	database, err := openReservedShard(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := e.wordFilterIdentity(path, database)
	if err != nil {
		t.Fatal(err)
	}
	filter, err := readWordFilterFile(path+wordFilterFileSuffix, identity)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	return identity, filter
}

func TestWordFilterGenerationAfterRootRecordRecovery(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "vault")
	e := newRestartFilterEngine(t, directory)
	word, url := restartWordForShard(e, 0, 1000)
	key := vault.Key(word + url)
	payload := rootRecordFixturePayload("valid-filter-restart")
	stored := encodeValue(payload)
	putRootRecordQuarantine(t, e.shards[1], rootRecord{key: key, stored: stored})
	buildRestartFilters(t, e)
	if e.wordFilters[0].mayContain(xxhash.Sum64String(word)) {
		t.Fatal("filter admitted the term before root recovery")
	}
	closeRestartEngine(t, e)
	recovery := recognizedRootRecordRecovery(payload)
	reopened := openRestartFilterEngine(
		t,
		directory,
		nil,
		WithWordFilter(testBucket, testWordWidth),
		WithRootRecordRecovery(testBucket, recovery.accept),
	)
	defer closeRestartEngine(t, reopened)
	if !reopened.wordFilters[0].degraded ||
		reopened.canSkipShard(0, testBucket, vault.Key(word)) || scanWord(t, reopened, word) != 1 {
		t.Fatal("root recovery reused a stale filter or hid the recovered term")
	}
	assertStoredFixture(t, reopened, key, stored)
	assertQuarantinedKeys(t, reopened)
}

func TestWordFilterGenerationConsumptionSurvivesRemovalFailure(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "vault")
	e := newRestartFilterEngine(t, directory)
	word, url := restartWordForShard(e, 0, 0)
	putWord(t, e, word, url)
	buildRestartFilters(t, e)
	closeRestartEngine(t, e)
	path := shardPath(directory, 0) + wordFilterFileSuffix
	running := &engine{dir: directory, wordFilterBucket: testBucket, wordFilterWidth: testWordWidth}
	var err error
	running.shards = make([]*bolt.DB, minShards)
	for shard := range minShards {
		running.shards[shard], err = openReservedShard(shardPath(directory, shard), shard)
		if err != nil {
			t.Fatal(err)
		}
	}
	running.shards[0].NoSync = true
	originalUpdate, originalRemove := updateWordFilterGeneration, removeWordFilterFile
	observedDurable := false
	updateWordFilterGeneration = func(database *bolt.DB, fn func(*bolt.Tx) error) error {
		observedDurable = !database.NoSync
		return originalUpdate(database, fn)
	}
	removeWordFilterFile = func(name string) error {
		if name == path {
			return os.ErrPermission
		}
		return originalRemove(name)
	}
	var output bytes.Buffer
	progress := startupProgress{
		logger: slog.New(slog.NewJSONHandler(&output, nil)),
		clock:  time.Now,
	}
	filter, err := running.restoreWordFilter(0, progress)
	updateWordFilterGeneration, removeWordFilterFile = originalUpdate, originalRemove
	if err != nil || filter == nil || !observedDurable || !running.shards[0].NoSync {
		t.Fatalf(
			"restore = %v, %v, durable = %t, deferred = %t",
			filter,
			err,
			observedDurable,
			running.shards[0].NoSync,
		)
	}
	assertRestartWarning(t, output.Bytes(), wordFilterRestoreFailure, true)
	closeShards(running.shards)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("sidecar did not remain: %v", err)
	}
	reopened := openRestartFilterEngine(
		t,
		directory,
		nil,
		WithWordFilter(testBucket, testWordWidth),
	)
	defer closeRestartEngine(t, reopened)
	if !reopened.wordFilters[0].degraded || reopened.canSkipShard(0, testBucket, vault.Key(word)) ||
		scanWord(t, reopened, word) != 1 {
		t.Fatal("remaining sidecar was reused or hid a stored term")
	}
}

func TestWordFilterGenerationFailures(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "vault")
	e := newRestartFilterEngine(t, directory)
	buildRestartFilters(t, e)
	defer closeShards(e.shards)
	failure := errors.New("generation failure")
	for _, name := range []string{"random", "create", "put", "commit"} {
		t.Run(name, func(t *testing.T) {
			forceGenerationFailure(t, name, failure)
			before := shardTransactionIdentity(t, e.shards[0])
			var output bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
			stamped, err := e.checkpointShutdownShard(0, e.shards[0])
			slog.SetDefault(previous)
			if stamped || err != nil {
				t.Fatalf("generation failure checkpoint = %t, %v", stamped, err)
			}
			if after := shardTransactionIdentity(t, e.shards[0]); after != before+1 {
				t.Fatalf(
					"transaction identity = %d after %d, want one fallback checkpoint",
					after,
					before,
				)
			}
			if identity, err := e.wordFilterIdentity(
				shardPath(directory, 0),
				e.shards[0],
			); err != nil ||
				identity.hasGeneration {
				t.Fatalf("failed stamp left a generation: %v", err)
			}
			assertRestartWarning(t, output.Bytes(), wordFilterSaveFailure, true)
		})
	}
	if err := saveWordFilterGeneration(e.shards[0]); err != nil {
		t.Fatal(err)
	}
	oldDelete := deleteWordFilterGeneration
	deleteWordFilterGeneration = func(*bolt.Tx, []byte) error { return failure }
	if err := consumeWordFilterGeneration(e.shards[0]); !errors.Is(err, failure) {
		t.Fatalf("delete failure = %v", err)
	}
	deleteWordFilterGeneration = oldDelete
	if err := consumeWordFilterGeneration(e.shards[0]); err != nil {
		t.Fatal(err)
	}
	if err := consumeWordFilterGeneration(e.shards[0]); err != nil {
		t.Fatal(err)
	}
}

func forceGenerationFailure(t *testing.T, name string, failure error) {
	t.Helper()
	oldRandom, oldCreate, oldPut, oldUpdate := newWordFilterGeneration, createWordFilterGeneration, storeWordFilterGeneration, updateWordFilterGeneration
	t.Cleanup(func() {
		newWordFilterGeneration, createWordFilterGeneration, storeWordFilterGeneration, updateWordFilterGeneration = oldRandom, oldCreate, oldPut, oldUpdate
	})
	switch name {
	case "random":
		newWordFilterGeneration = func([]byte) (int, error) { return 0, failure }
	case "create":
		createWordFilterGeneration = func(*bolt.Tx, []byte) (*bolt.Bucket, error) { return nil, failure }
	case "put":
		storeWordFilterGeneration = func(*bolt.Bucket, []byte, []byte) error { return failure }
	case "commit":
		updateWordFilterGeneration = func(*bolt.DB, func(*bolt.Tx) error) error { return failure }
	}
}

func TestWordFilterClosedShardRefusesIdentityAndConsumption(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "vault")
	e := newRestartFilterEngine(t, directory)
	path := shardPath(directory, 0)
	if _, err := e.wordFilterIdentity(path, e.shards[0]); err != nil {
		t.Fatal(err)
	}
	if err := e.shards[0].Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := e.wordFilterIdentity(path, e.shards[0]); err == nil {
		t.Fatal("closed shard supplied an identity")
	}
	if err := consumeWordFilterGeneration(e.shards[0]); err == nil {
		t.Fatal("closed shard allowed generation consumption")
	}
	closeShards(e.shards)
}

func TestWordFilterGenerationReservedBucket(t *testing.T) {
	e := openTestEngine(t)
	name := vault.Name(wordFilterGenerationBucket)
	var reserved *ReservedBucketNameError
	if err := e.Provision(name); !errors.As(err, &reserved) || reserved.Name != name {
		t.Fatalf("provision reserved bucket = %v", err)
	}
	if err := e.Provision("ordinary-generation-test"); err != nil {
		t.Fatal(err)
	}
	key := keyForShard(t, e, 0)
	if err := e.Update(context.Background(), func(tx vault.EngineTxn) error {
		return tx.Bucket(name).Put(key, []byte("invalid"))
	}); !errors.As(err, &reserved) {
		t.Fatalf("reserved write = %v", err)
	}
	if err := e.Update(context.Background(), func(tx vault.EngineTxn) error {
		return tx.Bucket(testBucket).Put(key, []byte("valid"))
	}); err != nil {
		t.Fatal(err)
	}
}

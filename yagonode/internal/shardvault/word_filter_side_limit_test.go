package shardvault

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/cespare/xxhash/v2"
	bolt "go.etcd.io/bbolt"
)

func TestWordFilterSaveRefusesSideSetThatRestoreRejects(t *testing.T) {
	for _, test := range []struct {
		name      string
		extra     uint64
		wantSaved bool
	}{
		{name: "at limit", wantSaved: true},
		{name: "over limit", extra: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := filepath.Join(t.TempDir(), "vault")
			e, words := newSideLimitEngine(t, directory)
			filter := e.wordFilters[0]
			limit := wordFilterFingerprints(filter) / 8
			if limit == 0 {
				t.Fatal("fixture filter has no side capacity")
			}
			for _, word := range words {
				filter.add(xxhash.Sum64String(word))
			}
			uncovered := addUncoveredWordFilterKeys(filter, limit+test.extra)
			var output bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
			err := e.Close()
			slog.SetDefault(previous)
			if err != nil {
				t.Fatalf("close: %v", err)
			}
			_, statErr := os.Stat(shardPath(directory, 0) + wordFilterFileSuffix)
			if (statErr == nil) != test.wantSaved {
				t.Fatalf("sidecar saved = %v, want %t", statErr, test.wantSaved)
			}
			assertSideLimitWarning(t, output.Bytes(), !test.wantSaved, limit+test.extra, filter)
			assertFreelistReopensWithoutRecoveryWrite(t, directory)
			assertSideLimitRestore(t, directory, test.wantSaved, uncovered)
		})
	}
}

func TestCleanShutdownStampsWordFilterInTheCheckpointTransaction(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "vault")
	e, _ := newSideLimitEngine(t, directory)
	e.wordFilters[1].degraded = true
	before := make([]int, minShards)
	for shard := range minShards {
		before[shard] = shardTransactionIdentity(t, e.shards[shard])
	}
	closeRestartEngine(t, e)
	for shard := range minShards {
		database, err := bolt.Open(shardPath(directory, shard), 0o600, freelistObservationOptions())
		if err != nil {
			t.Fatalf("reopen shard %d: %v", shard, err)
		}
		statistics := database.Stats()
		writes := statistics.TxStats.GetWrite()
		after := shardTransactionIdentity(t, database)
		stamped := false
		if err := database.View(func(transaction *bolt.Tx) error {
			stamped = transaction.Bucket([]byte(wordFilterGenerationBucket)) != nil
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := database.Close(); err != nil {
			t.Fatal(err)
		}
		if writes != 0 || after != before[shard]+1 || stamped != (shard != 1) {
			t.Fatalf(
				"shard %d writes/transactions/stamped = %d/%d->%d/%t",
				shard, writes, before[shard], after, stamped,
			)
		}
	}
}

func assertSideLimitRestore(t *testing.T, directory string, saved bool, uncovered []uint64) {
	t.Helper()
	var output bytes.Buffer
	reopened := openRestartFilterEngine(
		t,
		directory,
		&output,
		WithWordFilter(testBucket, testWordWidth),
	)
	defer closeRestartEngine(t, reopened)
	if !saved {
		assertRestartState(t, reopened, map[int]bool{0: true})
		assertWordFilterRestoreRecord(t, lastStartupRecord(t, output.Bytes()), minShards-1, 1)
		return
	}
	assertRestartState(t, reopened, nil)
	assertWordFilterRestoreRecord(t, lastStartupRecord(t, output.Bytes()), minShards, 0)
	for _, key := range uncovered {
		if !reopened.wordFilters[0].mayContain(key) {
			t.Fatalf("restored filter lost side key %d", key)
		}
	}
}

func newSideLimitEngine(t *testing.T, directory string) (*engine, []string) {
	t.Helper()
	e := newRestartFilterEngine(t, directory)
	words := make([]string, 0, 256)
	for candidate := 0; len(words) < cap(words); candidate++ {
		word, url := restartWordForShard(e, 0, candidate)
		putWord(t, e, word, url)
		words = append(words, word)
		number, err := strconv.Atoi(word[1:])
		if err != nil {
			t.Fatal(err)
		}
		candidate = number
	}
	for shard := 1; shard < minShards; shard++ {
		word, url := restartWordForShard(e, shard, 0)
		putWord(t, e, word, url)
	}
	buildRestartFilters(t, e)
	return e, words
}

func addUncoveredWordFilterKeys(filter *wordFilter, total uint64) []uint64 {
	keys := make([]uint64, 0, total)
	for candidate := uint64(1); uint64(len(keys)) < total; candidate++ {
		if _, present := filter.side[candidate]; present || filter.static.Contains(candidate) {
			continue
		}
		filter.add(candidate)
		keys = append(keys, candidate)
	}
	return keys
}

func assertSideLimitWarning(
	t *testing.T,
	raw []byte,
	want bool,
	sideKeys uint64,
	filter *wordFilter,
) {
	t.Helper()
	found := false
	for _, record := range decodeStartupRecords(t, raw) {
		if record["msg"] != wordFilterSaveSkipped {
			continue
		}
		found = true
		if record["level"] != "WARN" || record["shard"] != float64(1) ||
			record["sideKeys"] != float64(sideKeys) ||
			record["fingerprints"] != float64(wordFilterFingerprints(filter)) {
			t.Fatalf("save skipped record = %#v", record)
		}
	}
	if found != want {
		t.Fatalf("save skipped warning = %t, want %t", found, want)
	}
}

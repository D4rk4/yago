package shardvault

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestWordFilterCompactionBeforeRebuildDoesNotSave(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "vault")
	e := newRestartFilterEngine(t, directory)
	word, url := restartWordForShard(e, 0, 0)
	putWord(t, e, word, url)
	buildRestartFilters(t, e)
	forceRestartCompaction(t, e, 0)
	if !e.wordFilters[0].degraded {
		t.Fatal("compaction did not invalidate the filter")
	}
	closeRestartEngine(t, e)
	assertNoRestartFile(t, directory, 0)
	reopened := openRestartFilterEngine(
		t,
		directory,
		nil,
		WithWordFilter(testBucket, testWordWidth),
	)
	defer closeRestartEngine(t, reopened)
	assertRestartState(t, reopened, map[int]bool{0: true})
	if reopened.canSkipShard(0, testBucket, vault.Key(word)) || scanWord(t, reopened, word) != 1 {
		t.Fatal("compaction fallback missed a stored term")
	}
}

func TestWordFilterCompactionAfterRebuildRestoresPublishedShard(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "vault")
	e := newRestartFilterEngine(t, directory)
	word, url := restartWordForShard(e, 0, 0)
	putWord(t, e, word, url)
	buildRestartFilters(t, e)
	forceRestartCompaction(t, e, 0)
	if e.shards[0].Path() == shardPath(directory, 0) {
		t.Fatal("compaction did not retain the temporary database path")
	}
	buildRestartFilters(t, e)
	closeRestartEngine(t, e)
	reopened := openRestartFilterEngine(
		t,
		directory,
		nil,
		WithWordFilter(testBucket, testWordWidth),
	)
	defer closeRestartEngine(t, reopened)
	assertRestartState(t, reopened, nil)
	if reopened.canSkipShard(0, testBucket, vault.Key(word)) || scanWord(t, reopened, word) != 1 {
		t.Fatal("compacted shard lost its restored term")
	}
}

func TestWordFilterSplitBeforeRebuildDoesNotSaveNewShard(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "vault")
	e := newRestartFilterEngine(t, directory)
	for candidate := range 64 {
		putWord(t, e, "word"+pad(candidate), "url"+pad(candidate))
	}
	buildRestartFilters(t, e)
	grew, err := e.SplitStep(context.Background())
	if err != nil || !grew {
		t.Fatalf("split = %t, %v", grew, err)
	}
	if !e.wordFilters[minShards].degraded {
		t.Fatal("new shard filter was not conservative")
	}
	closeRestartEngine(t, e)
	assertNoRestartFile(t, directory, minShards)
	reopened := openRestartFilterEngine(
		t,
		directory,
		nil,
		WithWordFilter(testBucket, testWordWidth),
	)
	defer closeRestartEngine(t, reopened)
	assertRestartState(t, reopened, map[int]bool{minShards: true})
	for candidate := range 64 {
		word := "word" + pad(candidate)
		if scanWord(t, reopened, word) != 1 {
			t.Fatalf("split restart missed term %s", word)
		}
	}
}

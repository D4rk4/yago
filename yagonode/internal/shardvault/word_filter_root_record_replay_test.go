package shardvault

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestWordFilterRestartSurvivesConflictingRootRecords(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "vault")
	e := newRootRecordRestartEngine(t, directory, nil)
	word, url := restartWordForShard(e, 1, 0)
	putWord(t, e, word, url)
	putRootRecordQuarantine(t, e.shards[0], rootRecord{
		key:    []byte(word + url),
		stored: encodeValue(rootRecordFixturePayload("valid-confl")),
	})
	buildRestartFilters(t, e)
	closeRestartEngine(t, e)

	var output bytes.Buffer
	setAside := newRootRecordRestartEngine(t, directory, &output)
	assertRestartState(t, setAside, map[int]bool{0: true})
	assertWordFilterRestoreRecord(t, lastStartupRecord(t, output.Bytes()), minShards-1, 1)
	assertRootRecordReplayLog(t, output.String(), `"restored":0`, `"conflicts":1`)
	assertQuarantinedKeys(t, setAside)
	assertRootRecordConflictKeys(t, setAside, []byte(word+url))
	buildRestartFilters(t, setAside)
	closeRestartEngine(t, setAside)

	output.Reset()
	reopened := newRootRecordRestartEngine(t, directory, &output)
	defer closeRestartEngine(t, reopened)
	assertRestartState(t, reopened, nil)
	assertWordFilterRestoreRecord(t, lastStartupRecord(t, output.Bytes()), minShards, 0)
	if strings.Contains(output.String(), rootRecordRecoveryMessage) {
		t.Fatalf("set-aside conflict was replayed again: %s", output.String())
	}
	assertRootRecordConflictKeys(t, reopened, []byte(word+url))
	if reopened.canSkipShard(1, testBucket, vault.Key(word)) || scanWord(t, reopened, word) != 1 {
		t.Fatalf("conflicting term %s missed after restart", word)
	}
}

func TestWordFilterRestartRebuildsShardsChangedByRootRecordRestore(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "vault")
	e := newRootRecordRestartEngine(t, directory, nil)
	word, url := restartWordForShard(e, 1, 0)
	stored := encodeValue(rootRecordFixturePayload("valid-miss1"))
	putRootRecordQuarantine(t, e.shards[0], rootRecord{key: []byte(word + url), stored: stored})
	buildRestartFilters(t, e)
	closeRestartEngine(t, e)

	var output bytes.Buffer
	reopened := newRootRecordRestartEngine(t, directory, &output)
	defer closeRestartEngine(t, reopened)
	assertRestartState(t, reopened, map[int]bool{0: true, 1: true})
	assertWordFilterRestoreRecord(t, lastStartupRecord(t, output.Bytes()), minShards-2, 2)
	assertRootRecordReplayLog(t, output.String(), `"restored":1`, `"conflicts":0`)
	assertStoredFixture(t, reopened, []byte(word+url), stored)
	assertQuarantinedKeys(t, reopened)
	if scanWord(t, reopened, word) != 1 {
		t.Fatalf("restored term %s missed after restart", word)
	}
}

func newRootRecordRestartEngine(t *testing.T, directory string, output *bytes.Buffer) *engine {
	t.Helper()
	e := openRestartFilterEngine(
		t,
		directory,
		output,
		WithWordFilter(testBucket, testWordWidth),
		WithRootRecordRecovery(testBucket, func(_ vault.Key, raw []byte) bool {
			return bytes.HasPrefix(raw, []byte("valid-"))
		}),
	)
	if err := e.Provision(testBucket); err != nil {
		t.Fatalf("provision: %v", err)
	}

	return e
}

func assertRootRecordReplayLog(t *testing.T, logText string, fragments ...string) {
	t.Helper()
	for _, fragment := range append(fragments, rootRecordRecoveryMessage) {
		if !strings.Contains(logText, fragment) {
			t.Fatalf("recovery log %q lacks %q", logText, fragment)
		}
	}
}

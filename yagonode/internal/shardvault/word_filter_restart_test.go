package shardvault

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cespare/xxhash/v2"
	bolt "go.etcd.io/bbolt"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestWordFilterCleanRestartRestoresStaticAndNewTerms(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "vault")
	e := newRestartFilterEngine(t, directory)
	for shard := range minShards {
		word, url := restartWordForShard(e, shard, 0)
		putWord(t, e, word, url)
	}
	buildRestartFilters(t, e)
	staticWord, staticURL := restartWordForShard(e, 0, 0)
	sideWord, sideURL := restartWordForShard(e, 0, 1000)
	putWord(t, e, sideWord, sideURL)
	if err := e.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	for shard := range minShards {
		info, err := os.Stat(shardPath(directory, shard) + wordFilterFileSuffix)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("sidecar %d mode = %v, error %v", shard, info, err)
		}
	}
	var output bytes.Buffer
	reopened := openRestartFilterEngine(
		t,
		directory,
		&output,
		WithWordFilter(testBucket, testWordWidth),
	)
	defer closeRestartEngine(t, reopened)
	assertRestartState(t, reopened, nil)
	assertWordFilterRestoreRecord(t, lastStartupRecord(t, output.Bytes()), minShards, 0)
	for shard := range minShards {
		if _, err := os.Stat(
			shardPath(directory, shard) + wordFilterFileSuffix,
		); !errors.Is(
			err,
			os.ErrNotExist,
		) {
			t.Fatalf("shard %d sidecar remains: %v", shard, err)
		}
		word, url := restartWordForShard(reopened, shard, 0)
		if reopened.canSkipShard(shard, testBucket, vault.Key(word)) ||
			scanWord(t, reopened, word) != 1 {
			t.Fatalf("static term %s/%s missed on shard %d", word, url, shard)
		}
	}
	for _, word := range []string{staticWord, sideWord} {
		if reopened.canSkipShard(0, testBucket, vault.Key(word)) ||
			scanWord(t, reopened, word) != 1 {
			t.Fatalf("term %s missed after restart", word)
		}
	}
	if reopened.route(testBucket, vault.Key(staticWord+staticURL)) != 0 ||
		reopened.route(testBucket, vault.Key(sideWord+sideURL)) != 0 {
		t.Fatal("fixture terms did not route to shard zero")
	}
	if !reopened.canSkipShard(0, testBucket, vault.Key("absent00")) {
		t.Fatal("optimized filter did not skip absent term")
	}
}

func TestWordFilterCrashRejectsMissingAndStaleFiles(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "vault")
	e := newRestartFilterEngine(t, directory)
	for shard := range minShards {
		word, url := restartWordForShard(e, shard, 0)
		putWord(t, e, word, url)
	}
	buildRestartFilters(t, e)
	closeRestartEngine(t, e)
	old, err := os.ReadFile(shardPath(directory, 0) + wordFilterFileSuffix)
	if err != nil {
		t.Fatal(err)
	}
	running := openRestartFilterEngine(t, directory, nil, WithWordFilter(testBucket, testWordWidth))
	assertRestartState(t, running, nil)
	for shard := range minShards {
		word, url := restartWordForShard(running, shard, 2000)
		putWord(t, running, word, url)
	}
	closeShards(running.shards)
	if err := os.WriteFile(shardPath(directory, 0)+wordFilterFileSuffix, old, 0o600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	reopened := openRestartFilterEngine(
		t,
		directory,
		&output,
		WithWordFilter(testBucket, testWordWidth),
	)
	defer closeRestartEngine(t, reopened)
	missing := make(map[int]bool)
	for shard := range minShards {
		missing[shard] = true
		word, _ := restartWordForShard(reopened, shard, 2000)
		if reopened.canSkipShard(shard, testBucket, vault.Key(word)) ||
			scanWord(t, reopened, word) != 1 {
			t.Fatalf("crash recovery missed shard %d", shard)
		}
	}
	assertRestartState(t, reopened, missing)
	assertWordFilterRestoreRecord(t, lastStartupRecord(t, output.Bytes()), 0, minShards)
	assertNoRestartWarnings(t, output.Bytes())
}

func TestWordFilterRestartInvalidatesBindingsAndFiles(t *testing.T) {
	tests := []struct {
		name    string
		change  func(*testing.T, string)
		option  Option
		all     bool
		warning bool
	}{
		{name: "missing", change: func(t *testing.T, path string) { removeRestartFile(t, path) }},
		{name: "bucket", option: WithWordFilter(vault.Name("other"), testWordWidth), all: true},
		{name: "width", option: WithWordFilter(testBucket, testWordWidth+1), all: true},
		{name: "inode", change: replaceRestartShard},
		{name: "device", change: changeRestartIdentity(28)},
		{name: "transaction", change: changeRestartIdentity(44)},
		{name: "checksum", change: corruptRestartChecksum, warning: true},
		{name: "geometry", change: changeRestartIdentity(84), warning: true},
		{name: "generation", change: changeRestartIdentity(60)},
		{name: "mtime", change: changeRestartIdentity(52)},
		{name: "magic", change: changeRestartIdentity(0), warning: true},
		{name: "version", change: changeRestartIdentity(8), warning: true},
		{name: "truncated", change: truncateRestartFile, warning: true},
		{name: "read failure", change: replaceRestartFileWithDirectory, warning: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			directory := filepath.Join(t.TempDir(), "vault")
			e := newRestartFilterEngine(t, directory)
			buildRestartFilters(t, e)
			closeRestartEngine(t, e)
			path := shardPath(directory, 0) + wordFilterFileSuffix
			if test.change != nil {
				test.change(t, path)
			}
			option := test.option
			if option == nil {
				option = WithWordFilter(testBucket, testWordWidth)
			}
			var output bytes.Buffer
			reopened := openRestartFilterEngine(t, directory, &output, option)
			defer closeRestartEngine(t, reopened)
			missing := map[int]bool{0: true}
			if test.all {
				for shard := range minShards {
					missing[shard] = true
				}
			}
			assertRestartState(t, reopened, missing)
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("sidecar was not consumed: %v", err)
			}
			assertRestartWarning(t, output.Bytes(), wordFilterRestoreFailure, test.warning)
		})
	}
}

func TestWordFilterDegradedAndCheckpointFailureDoNotSave(t *testing.T) {
	t.Run("degraded", func(t *testing.T) {
		directory := filepath.Join(t.TempDir(), "vault")
		e := newRestartFilterEngine(t, directory)
		closeRestartEngine(t, e)
		assertNoRestartFile(t, directory, 0)
		reopened := openRestartFilterEngine(
			t,
			directory,
			nil,
			WithWordFilter(testBucket, testWordWidth),
		)
		defer closeRestartEngine(t, reopened)
		if !reopened.wordFilters[0].degraded {
			t.Fatal("missing degraded filter did not rebuild")
		}
	})
	t.Run("checkpoint failure", func(t *testing.T) {
		directory := filepath.Join(t.TempDir(), "vault")
		e := newRestartFilterEngine(t, directory)
		buildRestartFilters(t, e)
		checkpointError := errors.New("checkpoint refused")
		err := closeShardDatabases(e.shards, false, shardShutdownOperations{
			checkpoint: func(shard int, database *bolt.DB) (bool, error) {
				if shard == 0 {
					return false, checkpointError
				}
				return e.checkpointShutdownShard(shard, database)
			},
			saveWordFilter: e.saveWordFilter,
			sync:           syncDB,
			close:          closeDB,
		})
		if !errors.Is(err, checkpointError) {
			t.Fatalf("checkpoint result = %v", err)
		}
		assertNoRestartFile(t, directory, 0)
		reopened := openRestartFilterEngine(
			t,
			directory,
			nil,
			WithWordFilter(testBucket, testWordWidth),
		)
		defer closeRestartEngine(t, reopened)
		assertRestartState(t, reopened, map[int]bool{0: true})
	})
}

func TestWordFilterUncertainShardDoesNotSave(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "vault")
	e := newRestartFilterEngine(t, directory)
	for shard := range 2 {
		word, url := restartWordForShard(e, shard, 0)
		putWord(t, e, word, url)
	}
	buildRestartFilters(t, e)
	e.shardFailures[0] = errors.New("uncertain shard publication")
	closeRestartEngine(t, e)
	assertNoRestartFile(t, directory, 0)
	if _, err := os.Stat(shardPath(directory, 1) + wordFilterFileSuffix); err != nil {
		t.Fatalf("healthy shard filter was not saved: %v", err)
	}
	reopened := openRestartFilterEngine(
		t,
		directory,
		nil,
		WithWordFilter(testBucket, testWordWidth),
	)
	defer closeRestartEngine(t, reopened)
	assertRestartState(t, reopened, map[int]bool{0: true})
	for shard := range 2 {
		word, _ := restartWordForShard(reopened, shard, 0)
		if reopened.canSkipShard(shard, testBucket, vault.Key(word)) ||
			scanWord(t, reopened, word) != 1 {
			t.Fatalf("uncertain shard recovery missed term on shard %d", shard)
		}
	}
}

func TestWordFilterSaveFailureIsConservative(t *testing.T) {
	t.Run("save", func(t *testing.T) {
		directory := filepath.Join(t.TempDir(), "vault")
		e := newRestartFilterEngine(t, directory)
		buildRestartFilters(t, e)
		original := writeWordFilterFile
		writeWordFilterFile = func(path string, data []byte, mode os.FileMode) error {
			if path == shardPath(directory, 0)+wordFilterFileSuffix {
				if err := os.WriteFile(path, data[:1], mode); err != nil {
					return fmt.Errorf("write partial sidecar: %w", err)
				}
				return errors.New("partial write")
			}
			return original(path, data, mode)
		}
		t.Cleanup(func() { writeWordFilterFile = original })
		var output bytes.Buffer
		previous := slog.Default()
		slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
		t.Cleanup(func() { slog.SetDefault(previous) })
		closeRestartEngine(t, e)
		assertNoRestartFile(t, directory, 0)
		assertRestartWarning(t, output.Bytes(), wordFilterSaveFailure, true)
		reopened := openRestartFilterEngine(
			t,
			directory,
			nil,
			WithWordFilter(testBucket, testWordWidth),
		)
		defer closeRestartEngine(t, reopened)
		assertRestartState(t, reopened, map[int]bool{0: true})
	})
}

func TestWordFilterDisabledDoesNotSaveOrConsumeFiles(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "vault")
	e := newRestartFilterEngine(t, directory)
	buildRestartFilters(t, e)
	closeRestartEngine(t, e)
	path := shardPath(directory, 0) + wordFilterFileSuffix
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	disabled := openRestartFilterEngine(t, directory, nil)
	if disabled.wordFilterMaintenance != nil || len(disabled.wordFilters) != 0 {
		t.Fatal("disabled filter initialized maintenance")
	}
	closeRestartEngine(t, disabled)
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("disabled engine changed sidecar: %v", err)
	}
	reopened := openRestartFilterEngine(
		t,
		directory,
		nil,
		WithWordFilter(testBucket, testWordWidth),
	)
	defer closeRestartEngine(t, reopened)
	for shard := range minShards {
		if !reopened.wordFilters[shard].degraded {
			t.Fatalf("disabled engine checkpoint did not invalidate shard %d", shard)
		}
	}
}

func newRestartFilterEngine(t *testing.T, directory string) *engine {
	t.Helper()
	e := openRestartFilterEngine(t, directory, nil, WithWordFilter(testBucket, testWordWidth))
	if err := e.Provision(testBucket); err != nil {
		t.Fatalf("provision: %v", err)
	}
	return e
}

func openRestartFilterEngine(
	t *testing.T,
	directory string,
	output *bytes.Buffer,
	options ...Option,
) *engine {
	t.Helper()
	progress := startupProgress{logger: slog.New(slog.DiscardHandler), clock: time.Now}
	if output != nil {
		progress.logger = slog.New(slog.NewJSONHandler(output, nil))
	}
	e, err := openEngineWithStartupProgress(directory, 1<<20, progress, options...)
	if err != nil {
		t.Fatalf("open engine: %v", err)
	}
	return e
}

func buildRestartFilters(t *testing.T, e *engine) {
	t.Helper()
	e.startWordFilterMaintenance()
	waitForWordFilterMaintenance(t, e)
	e.stopWordFilterMaintenance()
}

func closeRestartEngine(t *testing.T, e *engine) {
	t.Helper()
	if err := e.Close(); err != nil {
		t.Fatalf("close engine: %v", err)
	}
}

func restartWordForShard(e *engine, shard, start int) (string, string) {
	for candidate := start; ; candidate++ {
		word := fmt.Sprintf("w%07d", candidate)
		url := fmt.Sprintf("url-%d", candidate)
		if e.route(testBucket, vault.Key(word+url)) == shard {
			return word, url
		}
	}
}

func assertRestartState(t *testing.T, e *engine, rebuilding map[int]bool) {
	t.Helper()
	for shard, filter := range e.wordFilters {
		_, pending := e.wordFilterMaintenance.pending[shard]
		if filter.degraded != rebuilding[shard] || pending != rebuilding[shard] {
			t.Fatalf(
				"shard %d degraded/pending = %t/%t, want %t",
				shard,
				filter.degraded,
				pending,
				rebuilding[shard],
			)
		}
	}
}

func lastStartupRecord(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	records := decodeStartupRecords(t, raw)
	return records[len(records)-1]
}

func assertRestartWarning(t *testing.T, raw []byte, message string, want bool) {
	t.Helper()
	found := false
	for _, record := range decodeStartupRecords(t, raw) {
		if record["msg"] == message {
			found = true
			if record["level"] != "WARN" || record["shard"] != float64(1) ||
				record["error"] == nil {
				t.Fatalf("warning = %#v", record)
			}
		}
	}
	if found != want {
		t.Fatalf("warning %q present = %t, want %t", message, found, want)
	}
}

func assertNoRestartWarnings(t *testing.T, raw []byte) {
	t.Helper()
	assertRestartWarning(t, raw, wordFilterRestoreFailure, false)
}

func assertNoRestartFile(t *testing.T, directory string, shard int) {
	t.Helper()
	if _, err := os.Stat(
		shardPath(directory, shard) + wordFilterFileSuffix,
	); !errors.Is(
		err,
		os.ErrNotExist,
	) {
		t.Fatalf("shard %d sidecar exists: %v", shard, err)
	}
}

func removeRestartFile(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

func changeRestartIdentity(offset int) func(*testing.T, string) {
	return func(t *testing.T, path string) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		data[offset] ^= 0x80
		checksumRestartFile(data)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func corruptRestartChecksum(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)-1] ^= 1
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func truncateRestartFile(t *testing.T, path string) {
	t.Helper()
	if err := os.Truncate(path, 4); err != nil {
		t.Fatal(err)
	}
}

func replaceRestartFileWithDirectory(t *testing.T, path string) {
	t.Helper()
	removeRestartFile(t, path)
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

func replaceRestartShard(t *testing.T, file string) {
	t.Helper()
	path := file[:len(file)-len(wordFilterFileSuffix)]
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	replacement := path + ".replacement"
	if err := os.WriteFile(replacement, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
}

func checksumRestartFile(data []byte) {
	binary.LittleEndian.PutUint64(
		data[len(data)-wordFilterFileTrailerSize:],
		xxhash.Sum64(data[:len(data)-wordFilterFileTrailerSize]),
	)
}

func forceRestartCompaction(t *testing.T, e *engine, shard int) {
	t.Helper()
	oldFloor, oldRatio := compactMinBytes, compactFreeRatio
	compactMinBytes, compactFreeRatio = 0, 4
	t.Cleanup(func() { compactMinBytes, compactFreeRatio = oldFloor, oldRatio })
	_, compacted, err := e.compactShard(context.Background(), shard)
	if err != nil || !compacted {
		t.Fatalf("compact shard: %t, %v", compacted, err)
	}
}

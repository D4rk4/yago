package shardvault

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/FastFilter/xorfilter"
	"github.com/cespare/xxhash/v2"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestWordFilterSideSetBoundOnRestore(t *testing.T) {
	for _, extra := range []int{0, 1} {
		t.Run(map[int]string{0: "at bound", 1: "above bound"}[extra], func(t *testing.T) {
			testWordFilterSideSetBound(t, extra)
		})
	}
}

func testWordFilterSideSetBound(t *testing.T, extra int) {
	t.Helper()
	directory := filepath.Join(t.TempDir(), "vault")
	e := newRestartFilterEngine(t, directory)
	word, url := restartWordForShard(e, 0, 0)
	putWord(t, e, word, url)
	other, otherURL := restartWordForShard(e, 0, 1000)
	putWord(t, e, other, otherURL)
	third, thirdURL := restartWordForShard(e, 0, 2000)
	putWord(t, e, third, thirdURL)
	buildRestartFilters(t, e)
	closeRestartEngine(t, e)
	path := shardPath(directory, 0) + wordFilterFileSuffix
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	database, err := openReservedShard(shardPath(directory, 0), 0)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := e.wordFilterIdentity(shardPath(directory, 0), database)
	if err != nil {
		t.Fatal(err)
	}
	filter, err := decodeWordFilterFile(bytes.NewReader(data), int64(len(data)), identity)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	if len(filter.static.Fingerprints)%8 != 0 {
		t.Fatalf(
			"fingerprint length %d does not reach the exact bound",
			len(filter.static.Fingerprints),
		)
	}
	limit := len(filter.static.Fingerprints) / 8
	filter.side = make(map[uint64]struct{}, limit+extra)
	for key := uint64(0); len(filter.side) < limit+extra; key++ {
		if !filter.static.Contains(key) {
			filter.side[key] = struct{}{}
		}
	}
	if err := os.WriteFile(
		path,
		encodeWordFilterFile(identity, filter),
		0o600,
	); err != nil {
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
	if extra == 0 {
		assertRestartState(t, reopened, nil)
		assertWordFilterRestoreRecord(t, lastStartupRecord(t, output.Bytes()), minShards, 0)
	} else {
		assertRestartState(t, reopened, map[int]bool{0: true})
		assertWordFilterRestoreRecord(
			t,
			lastStartupRecord(t, output.Bytes()),
			minShards-1,
			1,
		)
	}
	if reopened.canSkipShard(0, testBucket, vault.Key(word)) ||
		scanWord(t, reopened, word) != 1 ||
		scanWord(t, reopened, other) != 1 ||
		scanWord(t, reopened, third) != 1 {
		t.Fatal("side bound hid a stored term")
	}
}

func TestWordFilterMissingGenerationRefusesRestore(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "vault")
	e := newRestartFilterEngine(t, directory)
	buildRestartFilters(t, e)
	closeRestartEngine(t, e)
	path := shardPath(directory, 0)
	data, err := os.ReadFile(path + wordFilterFileSuffix)
	if err != nil {
		t.Fatal(err)
	}
	database, err := openReservedShard(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := e.wordFilterIdentity(path, database)
	if err != nil {
		t.Fatal(err)
	}
	filter, err := decodeWordFilterFile(bytes.NewReader(data), int64(len(data)), identity)
	if err != nil {
		t.Fatal(err)
	}
	if err := consumeWordFilterGeneration(database); err != nil {
		t.Fatal(err)
	}
	current, err := e.wordFilterIdentity(path, database)
	if err != nil {
		t.Fatal(err)
	}
	if current.hasGeneration {
		t.Fatal("generation remained after consumption")
	}
	current.hasGeneration = true
	if err := os.WriteFile(
		path+wordFilterFileSuffix,
		encodeWordFilterFile(current, filter),
		0o600,
	); err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := openRestartFilterEngine(
		t,
		directory,
		nil,
		WithWordFilter(testBucket, testWordWidth),
	)
	defer closeRestartEngine(t, reopened)
	assertRestartState(t, reopened, map[int]bool{0: true})
}

func TestWordFilterSideSetEncodingDropsCoveredTerms(t *testing.T) {
	filter, err := xorfilter.NewBinaryFuse[uint8]([]uint64{1, 2, 3})
	if err != nil {
		t.Fatal(err)
	}
	data := encodeWordFilterFile(
		wordFilterIdentity{},
		&wordFilter{static: filter, side: map[uint64]struct{}{1: {}}},
	)
	if side := binary.LittleEndian.Uint64(data[108:116]); side != 0 {
		t.Fatalf("covered side entries = %d", side)
	}
	if xxhash.Sum64(data[:len(data)-8]) != binary.LittleEndian.Uint64(data[len(data)-8:]) {
		t.Fatal("checksum does not cover the new header")
	}
}

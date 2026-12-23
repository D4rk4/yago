package frontiercheckpoint

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/fnv"
	"maps"
	"math"
	"os"
	"path/filepath"
	"testing"

	bolt "go.etcd.io/bbolt"
)

const noFreePageList = uint64(math.MaxUint64)

func freePageListPage(t *testing.T, path string) uint64 {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read frontier state: %v", err)
	}
	newestTransaction, listPage, valid := uint64(0), uint64(0), false
	for page := range 2 {
		meta := content[page*os.Getpagesize()+16:]
		sum := fnv.New64a()
		_, _ = sum.Write(meta[:56])
		if binary.LittleEndian.Uint64(meta[56:]) != sum.Sum64() {
			continue
		}
		if transaction := binary.LittleEndian.Uint64(meta[48:]); transaction >= newestTransaction {
			newestTransaction = transaction
			listPage = binary.LittleEndian.Uint64(meta[32:])
			valid = true
		}
	}
	if !valid {
		t.Fatal("frontier state has no valid meta page")
	}

	return listPage
}

func unclosedCopy(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read open frontier state: %v", err)
	}
	copyPath := filepath.Join(t.TempDir(), "unclosed.db")
	if err := os.WriteFile(copyPath, content, 0o600); err != nil {
		t.Fatalf("copy open frontier state: %v", err)
	}

	return copyPath
}

func everyRecord(t *testing.T, checkpoint *FrontierCheckpoint) map[string]string {
	t.Helper()
	records := make(map[string]string)
	var collect func(string, *bolt.Bucket) error
	collect = func(name string, bucket *bolt.Bucket) error {
		return bucket.ForEach(func(key, value []byte) error {
			path := fmt.Sprintf("%s/%x", name, key)
			if value == nil {
				return collect(path, bucket.Bucket(key))
			}
			records[path] = string(value)

			return nil
		})
	}
	if err := checkpoint.database.View(func(transaction *bolt.Tx) error {
		return transaction.ForEach(func(name []byte, bucket *bolt.Bucket) error {
			return collect(string(name), bucket)
		})
	}); err != nil {
		t.Fatalf("read every frontier record: %v", err)
	}

	return records
}

func requireConsistentPages(t *testing.T, checkpoint *FrontierCheckpoint) {
	t.Helper()
	if err := checkpoint.database.View(func(transaction *bolt.Tx) error {
		var problems []error
		for problem := range transaction.Check() {
			problems = append(problems, problem)
		}

		return errors.Join(problems...)
	}); err != nil {
		t.Fatalf("frontier state page check: %v", err)
	}
}

func admitFrontierPages(t *testing.T, checkpoint *FrontierCheckpoint, run string) {
	t.Helper()
	provenance := []byte(run)
	beginTestRun(t, checkpoint, provenance, []byte(run+"-identity"))
	pages := make([]Page, 0, 64)
	for index := range cap(pages) {
		pages = append(pages, testPage(
			fmt.Sprintf("https://example.com/%s/%d", run, index),
			"example.com",
			fmt.Sprintf("%s-observation-%d", run, index),
			0,
		))
	}
	if _, err := checkpoint.Admit(testContext, provenance, pages); err != nil {
		t.Fatalf("admit frontier pages: %v", err)
	}
}

func TestCloseSavesTheFreePageList(t *testing.T) {
	path := testCheckpointPath(t)
	checkpoint := openTestCheckpoint(t, path)
	admitFrontierPages(t, checkpoint, "saved")
	if err := checkpoint.Close(); err != nil {
		t.Fatalf("close checkpoint: %v", err)
	}
	if freePageListPage(t, path) == noFreePageList {
		t.Fatal("closed frontier state has no saved free page list")
	}
}

func TestCommitsDoNotWriteTheFreePageList(t *testing.T) {
	path := testCheckpointPath(t)
	checkpoint := openTestCheckpoint(t, path)
	admitFrontierPages(t, checkpoint, "open")
	if checkpoint.database.FreelistType != bolt.FreelistMapType {
		t.Fatalf("free page list type = %q", checkpoint.database.FreelistType)
	}
	if page := freePageListPage(t, unclosedCopy(t, path)); page != noFreePageList {
		t.Fatalf("committed frontier state wrote a free page list at page %d", page)
	}
}

func TestUnclosedFrontierStateReopensWithEveryCommittedRecord(t *testing.T) {
	path := testCheckpointPath(t)
	checkpoint := openTestCheckpoint(t, path)
	admitFrontierPages(t, checkpoint, "first")
	admitFrontierPages(t, checkpoint, "second")
	committed := everyRecord(t, checkpoint)
	copyPath := unclosedCopy(t, path)
	if freePageListPage(t, copyPath) != noFreePageList {
		t.Fatal("unclosed copy carries a saved free page list")
	}
	recovered := openTestCheckpoint(t, copyPath)
	if !maps.Equal(committed, everyRecord(t, recovered)) {
		t.Fatal("unclosed frontier state lost committed records")
	}
	requireConsistentPages(t, recovered)
}

func TestRepeatedOpenWriteCloseCyclesKeepEveryRecord(t *testing.T) {
	path := testCheckpointPath(t)
	committed := make(map[string]string)
	for cycle := range 4 {
		checkpoint := openTestCheckpoint(t, path)
		if cycle > 0 && !maps.Equal(committed, everyRecord(t, checkpoint)) {
			t.Fatalf("cycle %d lost committed records", cycle)
		}
		admitFrontierPages(t, checkpoint, fmt.Sprintf("cycle-%d", cycle))
		requireConsistentPages(t, checkpoint)
		committed = everyRecord(t, checkpoint)
		if err := checkpoint.Close(); err != nil {
			t.Fatalf("close cycle %d: %v", cycle, err)
		}
		if freePageListPage(t, path) == noFreePageList {
			t.Fatalf("cycle %d saved no free page list", cycle)
		}
	}
}

func TestDefaultOptionFrontierStateUpgradesAndKeepsItsData(t *testing.T) {
	path := testCheckpointPath(t)
	writeRawCheckpoint(t, path, initializeSchema)
	database, err := bolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatalf("open default option frontier state: %v", err)
	}
	earlier := &FrontierCheckpoint{
		database:    database,
		stateGrowth: newFrontierStateGrowthGate(path, 0),
	}
	admitFrontierPages(t, earlier, "earlier")
	committed := everyRecord(t, earlier)
	if err := database.Close(); err != nil {
		t.Fatalf("close default option frontier state: %v", err)
	}
	if freePageListPage(t, path) == noFreePageList {
		t.Fatal("default option fixture has no saved free page list")
	}
	upgraded := openTestCheckpoint(t, path)
	if !maps.Equal(committed, everyRecord(t, upgraded)) {
		t.Fatal("upgraded frontier state lost records")
	}
	requireConsistentPages(t, upgraded)
	if freePageListPage(t, path) != noFreePageList {
		t.Fatal("upgraded frontier state still writes the free page list on commit")
	}
	if err := upgraded.Close(); err != nil {
		t.Fatalf("close upgraded frontier state: %v", err)
	}
	if freePageListPage(t, path) == noFreePageList {
		t.Fatal("upgraded frontier state saved no free page list at close")
	}
}

func TestCompactedFrontierStateCarriesASavedFreePageList(t *testing.T) {
	path := testCheckpointPath(t)
	checkpoint := openTestCheckpoint(t, path)
	admitFrontierPages(t, checkpoint, "compacted")
	if err := checkpoint.Close(); err != nil {
		t.Fatalf("close checkpoint: %v", err)
	}
	compactedPath := filepath.Join(t.TempDir(), "compacted.db")
	if err := copyCompactedFrontierState(path, compactedPath); err != nil {
		t.Fatalf("compact frontier state: %v", err)
	}
	if freePageListPage(t, compactedPath) == noFreePageList {
		t.Fatal("compacted frontier state has no saved free page list")
	}
}

func TestFailedOpenAfterCommitsSavesTheFreePageList(t *testing.T) {
	path := testCheckpointPath(t)
	writeRawCheckpoint(t, path, func(transaction *bolt.Tx) error {
		if err := initializeSchema(transaction); err != nil {
			return err
		}

		return transaction.Bucket(runsBucket).Put([]byte("unreadable"), []byte("{"))
	})
	requireOpenError(t, path, ErrCorruptCheckpoint)
	if freePageListPage(t, path) == noFreePageList {
		t.Fatal("refused frontier state was left without a free page list")
	}
}

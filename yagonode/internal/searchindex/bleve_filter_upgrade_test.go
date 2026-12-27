package searchindex

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blevesearch/bleve/v2"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

type filterUpgradeAdmission struct {
	checks atomic.Int64
	limit  atomic.Int64
	err    error
}

func (admission *filterUpgradeAdmission) CheckGrowth() error {
	if admission.checks.Add(1) > admission.limit.Load() {
		return admission.err
	}
	return nil
}

type filterUpgradeIndexProbe struct {
	bleveIndexContract
	batchErr error
}

func (probe filterUpgradeIndexProbe) Batch(batch *bleve.Batch) error {
	if probe.batchErr != nil {
		return probe.batchErr
	}
	return probe.bleveIndexContract.Batch(batch)
}

type synchronizedFilterDirectory struct {
	mu             sync.Mutex
	document       documentstore.Document
	found          bool
	read           chan struct{}
	resume         chan struct{}
	presenceRead   chan struct{}
	presenceResume chan struct{}
}

func (directory *synchronizedFilterDirectory) Document(
	ctx context.Context,
	_ string,
) (documentstore.Document, bool, error) {
	directory.mu.Lock()
	document, found := directory.document, directory.found
	directory.mu.Unlock()
	close(directory.read)
	select {
	case <-directory.resume:
		return document, found, nil
	case <-ctx.Done():
		return documentstore.Document{}, false, ctx.Err()
	}
}

func (directory *synchronizedFilterDirectory) Count(context.Context) (int, error) {
	return 1, nil
}

func (directory *synchronizedFilterDirectory) DocumentExists(
	ctx context.Context,
	_ string,
) (bool, error) {
	directory.mu.Lock()
	found := directory.found
	directory.mu.Unlock()
	if directory.presenceRead != nil {
		close(directory.presenceRead)
		select {
		case <-directory.presenceResume:
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	return found, nil
}

func (directory *synchronizedFilterDirectory) replace(document documentstore.Document, found bool) {
	directory.mu.Lock()
	defer directory.mu.Unlock()
	directory.document, directory.found = document, found
}

func TestBleveFilterUpgradeSerializesIndexMutations(t *testing.T) {
	for _, action := range []string{"update", "delete"} {
		t.Run(action, func(t *testing.T) {
			original := filterParityDocuments()[0]
			index := newFilterUpgradeFixture(t, []documentstore.Document{original})
			directory := &synchronizedFilterDirectory{
				document: original,
				found:    true,
				read:     make(chan struct{}),
				resume:   make(chan struct{}),
			}
			index.documents = directory
			upgradeDone := make(chan error, 1)
			go func() {
				_, _, err := index.upgradeBleveFilterBatch(
					t.Context(),
					[]string{documentID(original)},
				)
				upgradeDone <- err
			}()
			<-directory.read
			replacement := original
			replacement.Title = "amber lantern replacement"
			replacement.Language = "de"
			directory.replace(replacement, action == "update")
			mutationDone := make(chan error, 1)
			go func() {
				if action == "update" {
					mutationDone <- index.Index(t.Context(), replacement)
				} else {
					mutationDone <- index.Delete(t.Context(), documentID(original))
				}
			}()
			select {
			case err := <-mutationDone:
				if err != nil {
					t.Error(err)
				}
			case <-time.After(500 * time.Millisecond):
				t.Error("index mutation blocked during the stored document read")
				close(directory.resume)
				<-mutationDone
				<-upgradeDone
				return
			}
			close(directory.resume)
			if err := <-upgradeDone; err != nil {
				t.Fatal(err)
			}
			held, err := diskShard(
				index.shards,
				documentID(original),
			).Document(documentID(original))
			if err != nil {
				t.Fatal(err)
			}
			if action == "delete" {
				if held != nil {
					t.Fatal("deleted document was restored")
				}
				return
			}
			current, err := newBleveFilterDocument(replacement)
			if err != nil || held == nil || filterUpgradeCandidate(held) != current.Candidate {
				t.Fatalf("replacement indexed revision = %v, %v", held, err)
			}
		})
	}
}

func TestBleveFilterUpgradeKeepsStoredDocumentAfterOrphanRead(t *testing.T) {
	for _, writeFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("index_before_recheck_%t", writeFirst), func(t *testing.T) {
			document := filterParityDocuments()[0]
			index := newFilterUpgradeFixture(t, []documentstore.Document{document})
			directory := &synchronizedFilterDirectory{
				read:           make(chan struct{}),
				resume:         make(chan struct{}),
				presenceRead:   make(chan struct{}),
				presenceResume: make(chan struct{}),
			}
			index.documents = directory
			index.documentPresence = directory
			upgradeDone := make(chan error, 1)
			go func() {
				_, _, err := index.upgradeBleveFilterBatch(
					t.Context(),
					[]string{documentID(document)},
				)
				upgradeDone <- err
			}()
			<-directory.read
			close(directory.resume)
			<-directory.presenceRead
			directory.replace(document, true)
			if writeFirst {
				if err := index.Index(t.Context(), document); err != nil {
					t.Fatal(err)
				}
			}
			close(directory.presenceResume)
			if err := <-upgradeDone; err != nil {
				t.Fatal(err)
			}
			if !writeFirst {
				if err := index.Index(t.Context(), document); err != nil {
					t.Fatal(err)
				}
			}
			held, err := diskShard(
				index.shards,
				documentID(document),
			).Document(documentID(document))
			current, currentErr := newBleveFilterDocument(document)
			if err != nil || currentErr != nil || held == nil ||
				filterUpgradeCandidate(held) != current.Candidate {
				t.Fatalf("document after first index write = %v, %v, %v", held, err, currentErr)
			}
		})
	}
}

func TestBleveFilterUpgradeRetriesStoragePressure(t *testing.T) {
	documents := filterBudgetDocuments()[:32]
	index := newFilterUpgradeFixture(t, documents)
	admission := &filterUpgradeAdmission{err: errors.New("storage pressure")}
	admission.limit.Store(1)
	done := make(chan error, 1)
	go func() {
		_, err := index.upgradeBleveFilters(t.Context(), admission, 10*time.Millisecond)
		done <- err
	}()
	deadline := time.After(5 * time.Second)
	for admission.checks.Load() < 2 {
		select {
		case <-deadline:
			t.Fatal("upgrade did not reach storage pressure")
		case <-time.After(5 * time.Millisecond):
		}
	}
	if hits := filterParityHits(
		t,
		index.alias,
		bleveFilterTerm(bleveFilterSchemaField, bleveFilterSchema),
	); len(
		hits,
	) != 16 {
		t.Fatalf("versioned documents during pressure = %d", len(hits))
	}
	admission.limit.Store(1_000_000)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("filter upgrade did not resume")
	}
	complete, err := index.bleveFilterUpgradeComplete(t.Context())
	if err != nil || !complete {
		t.Fatalf("upgrade complete = %t, %v", complete, err)
	}
	before := index.documents.(*fakeDocumentDirectory).loads
	upgraded, err := index.upgradeBleveFilters(t.Context(), nil, time.Millisecond)
	if err != nil || upgraded != 0 || index.documents.(*fakeDocumentDirectory).loads != before {
		t.Fatalf("unchanged upgrade = %d, %v", upgraded, err)
	}
}

func TestBleveFilterUpgradeRestartReadsOnlyMissingEntries(t *testing.T) {
	documents := filterBudgetDocuments()[:32]
	directory := newFakeDocumentDirectory(documents...)
	path := filepath.Join(t.TempDir(), "restart.bleve")
	index, err := NewBleveDiskIndex(t.Context(), path, directory, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, document := range documents {
		legacy, err := bleveDocumentFromStore(document)
		if err != nil {
			t.Fatal(err)
		}
		if err := diskShard(
			index.shards,
			documentID(document),
		).Index(documentID(document), legacy); err != nil {
			t.Fatal(err)
		}
	}
	ids, err := index.bleveFilterUpgradePage(t.Context(), nil)
	if err != nil || len(ids) != len(documents) {
		t.Fatalf("upgrade page = %d, %v", len(ids), err)
	}
	if _, _, err := index.upgradeBleveFilterBatch(t.Context(), ids[:16]); err != nil {
		t.Fatal(err)
	}
	if err := index.Close(); err != nil {
		t.Fatal(err)
	}
	directory.loads = 0
	index, err = NewBleveDiskIndex(
		t.Context(),
		path,
		directory,
		&fakeStoredDocuments{documents: documents},
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	select {
	case <-index.filterUpgradeDone:
	case <-time.After(5 * time.Second):
		t.Fatal("filter upgrade did not finish after restart")
	}
	if directory.loads != 16 {
		t.Fatalf("document reads after restart = %d, want 16", directory.loads)
	}
	complete, err := index.bleveFilterUpgradeComplete(t.Context())
	if err != nil || !complete {
		t.Fatalf("upgrade complete = %t, %v", complete, err)
	}
}

func TestBleveFilterUpgradePagesAllMissingEntries(t *testing.T) {
	documents := make([]documentstore.Document, bleveFilterUpgradePageDocuments+7)
	for position := range documents {
		documents[position] = documentstore.Document{
			NormalizedURL: fmt.Sprintf("https://upgrade.invalid/%06d", position),
			Title:         "amber lantern",
		}
	}
	index := newFilterUpgradeFixture(t, documents)
	first, err := index.bleveFilterUpgradePage(t.Context(), nil)
	if err != nil || len(first) != bleveFilterUpgradePageDocuments {
		t.Fatalf("first page = %d, %v", len(first), err)
	}
	last, err := index.bleveFilterUpgradePage(t.Context(), []string{first[len(first)-1]})
	if err != nil || len(last) != 7 {
		t.Fatalf("last page = %d, %v", len(last), err)
	}
	ids := append(first, last...)
	for start := 0; start < len(ids); start += bleveRebuildBatchDocuments {
		end := min(start+bleveRebuildBatchDocuments, len(ids))
		if _, _, err := index.upgradeBleveFilterBatch(t.Context(), ids[start:end]); err != nil {
			t.Fatal(err)
		}
	}
	complete, err := index.bleveFilterUpgradeComplete(t.Context())
	if err != nil || !complete {
		t.Fatalf("upgrade complete = %t, %v", complete, err)
	}
	remaining, err := index.bleveFilterUpgradePage(t.Context(), nil)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("remaining entries = %d, %v", len(remaining), err)
	}
}

func TestBleveFilterUpgradePropagatesFailures(t *testing.T) {
	document := filterBudgetDocuments()[0]
	index := newFilterUpgradeFixture(t, []documentstore.Document{document})
	failure := errors.New("upgrade failure")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := index.upgradeBleveFilterBatch(
		ctx,
		[]string{documentID(document)},
	); !errors.Is(
		err,
		context.Canceled,
	) {
		t.Fatalf("canceled batch error = %v", err)
	}
	directory := index.documents.(*fakeDocumentDirectory)
	directory.err = failure
	if _, _, err := index.upgradeBleveFilterBatch(
		t.Context(),
		[]string{documentID(document)},
	); !errors.Is(
		err,
		failure,
	) {
		t.Fatalf("document error = %v", err)
	}
	directory.err = nil
	number := diskShardNumber(index.shards, documentID(document))
	original := index.shards[number]
	index.shards[number] = filterUpgradeIndexProbe{bleveIndexContract: original, batchErr: failure}
	if _, _, err := index.upgradeBleveFilterBatch(
		t.Context(),
		[]string{documentID(document)},
	); !errors.Is(
		err,
		failure,
	) {
		t.Fatalf("index write error = %v", err)
	}
	index.shards[number] = original
	if upgraded, _, err := index.upgradeBleveFilterBatch(
		t.Context(),
		[]string{documentID(document)},
	); err != nil ||
		upgraded != 1 {
		t.Fatalf("recovered upgrade = %d, %v", upgraded, err)
	}
}

func TestBleveFilterUpgradeCloseCancelsStorageWait(t *testing.T) {
	document := filterBudgetDocuments()[0]
	index := newFilterUpgradeFixture(t, []documentstore.Document{document})
	admission := &filterUpgradeAdmission{err: errors.New("storage pressure")}
	index.startBleveFilterUpgrade(admission)
	deadline := time.After(2 * time.Second)
	for admission.checks.Load() == 0 {
		select {
		case <-deadline:
			t.Fatal("filter upgrade did not check storage")
		case <-time.After(5 * time.Millisecond):
		}
	}
	closed := make(chan error, 1)
	go func() { closed <- index.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("filter upgrade wait did not stop")
	}
}

func newFilterUpgradeFixture(t *testing.T, documents []documentstore.Document) *BleveDiskIndex {
	t.Helper()
	index, err := NewBleveDiskIndex(
		t.Context(),
		t.TempDir(),
		newFakeDocumentDirectory(documents...),
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	for _, document := range documents {
		legacy, err := bleveDocumentFromStore(document)
		if err != nil {
			t.Fatal(err)
		}
		if err := diskShard(
			index.shards,
			documentID(document),
		).Index(documentID(document), legacy); err != nil {
			t.Fatal(err)
		}
	}
	return index
}

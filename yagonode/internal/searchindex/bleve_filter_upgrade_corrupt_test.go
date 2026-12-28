package searchindex

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/blevesearch/bleve/v2"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func TestBleveFilterUpgradeKeepsUnpreparableStoredRecord(t *testing.T) {
	documents := filterBudgetDocuments()[:3]
	index := newFilterUpgradeFixture(t, documents)
	id := documentID(documents[1])
	directory := index.documents.(*fakeDocumentDirectory)
	invalid := directory.documents[id]
	invalid.FirstSeenAt = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	directory.documents[id] = invalid
	for attempt := 0; attempt < 2; attempt++ {
		upgraded, err := index.upgradeBleveFilters(t.Context(), nil, time.Millisecond)
		if err != nil || upgraded != 2-2*attempt {
			t.Fatalf("upgrade attempt %d = %d, %v", attempt, upgraded, err)
		}
		query := withBleveFilterCandidates(
			bleve.NewMatchAllQuery(), SearchRequest{Language: "unmatched"},
		)
		if hits := filterParityHits(t, index.alias, query); len(hits) != 1 || hits[0].ID != id {
			t.Fatalf("unpreparable residual candidates = %#v", hits)
		}
	}
}

type filterUpgradeReadFailure struct {
	documentstore.DocumentDirectory
	id  string
	err error
}

func (directory filterUpgradeReadFailure) Document(
	ctx context.Context,
	id string,
) (documentstore.Document, bool, error) {
	if id == directory.id {
		return documentstore.Document{}, false, directory.err
	}
	document, found, err := directory.DocumentDirectory.Document(ctx, id)
	if err != nil {
		return document, found, fmt.Errorf("read document: %w", err)
	}
	return document, found, nil
}

func TestBleveFilterUpgradeStopsForDocumentReadFailure(t *testing.T) {
	document := filterBudgetDocuments()[0]
	index := newFilterUpgradeFixture(t, []documentstore.Document{document})
	original := index.documents
	failure := errors.New("read failure")
	index.documents = filterUpgradeReadFailure{
		DocumentDirectory: original, id: documentID(document), err: fmt.Errorf("read: %w", failure),
	}
	if _, err := index.upgradeBleveFilters(
		t.Context(),
		nil,
		time.Millisecond,
	); !errors.Is(
		err,
		failure,
	) {
		t.Fatalf("upgrade error = %v", err)
	}
	index.documents = original
	if upgraded, err := index.upgradeBleveFilters(
		t.Context(),
		nil,
		time.Millisecond,
	); err != nil ||
		upgraded != 1 {
		t.Fatalf("recovered upgrade = %d, %v", upgraded, err)
	}
}

type filterUpgradePresenceCancellation struct {
	cancel context.CancelFunc
}

func (presence filterUpgradePresenceCancellation) DocumentExists(
	context.Context,
	string,
) (bool, error) {
	presence.cancel()
	return true, nil
}

func TestBleveFilterUpgradeChecksOrphanPresence(t *testing.T) {
	document := filterBudgetDocuments()[0]
	id := documentID(document)
	index := newFilterUpgradeFixture(t, []documentstore.Document{document})
	directory := index.documents.(*fakeDocumentDirectory)
	delete(directory.documents, id)
	failure := errors.New("presence failure")
	directory.presenceErr = failure
	if _, _, err := testUpgradeBleveFilterBatch(
		index,
		t.Context(),
		[]string{id},
	); !errors.Is(
		err,
		failure,
	) {
		t.Fatalf("presence error = %v", err)
	}
	if held, err := diskShard(index.shards, id).Document(id); err != nil || held == nil {
		t.Fatalf("entry after presence error = %v, %v", held, err)
	}
	directory.presenceErr = nil
	if written, skipped, err := testUpgradeBleveFilterBatch(
		index,
		t.Context(),
		[]string{id},
	); err != nil || written != 1 ||
		skipped != 0 {
		t.Fatalf("orphan removal = %d, %d, %v", written, skipped, err)
	}
	if held, err := diskShard(index.shards, id).Document(id); err != nil || held != nil {
		t.Fatalf("entry after orphan removal = %v, %v", held, err)
	}
}

func TestBleveFilterUpgradeRetainsUnverifiedAbsence(t *testing.T) {
	document := filterBudgetDocuments()[0]
	id := documentID(document)
	index := newFilterUpgradeFixture(t, []documentstore.Document{document})
	delete(index.documents.(*fakeDocumentDirectory).documents, id)
	index.documentPresence = nil
	if written, skipped, err := testUpgradeBleveFilterBatch(
		index,
		t.Context(),
		[]string{id},
	); err != nil || written != 0 ||
		skipped != 1 {
		t.Fatalf("unverified absence = %d, %d, %v", written, skipped, err)
	}
	if held, err := diskShard(index.shards, id).Document(id); err != nil || held == nil {
		t.Fatalf("unverified index entry = %v, %v", held, err)
	}
}

func TestBleveFilterUpgradeStopsAfterPresenceCancellation(t *testing.T) {
	document := filterBudgetDocuments()[0]
	id := documentID(document)
	index := newFilterUpgradeFixture(t, []documentstore.Document{document})
	delete(index.documents.(*fakeDocumentDirectory).documents, id)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	index.documentPresence = filterUpgradePresenceCancellation{cancel: cancel}
	if _, _, err := testUpgradeBleveFilterBatch(
		index,
		ctx,
		[]string{id},
	); !errors.Is(
		err,
		context.Canceled,
	) {
		t.Fatalf("presence cancellation = %v", err)
	}
	if held, err := diskShard(index.shards, id).Document(id); err != nil || held == nil {
		t.Fatalf("entry after presence cancellation = %v, %v", held, err)
	}
}

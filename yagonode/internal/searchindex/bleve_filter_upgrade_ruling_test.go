package searchindex

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	bleveindex "github.com/blevesearch/bleve_index_api"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/memvault"
)

func TestBleveFilterUpgradeMatchesRebuild(t *testing.T) {
	seen := time.Unix(1_700_000_000, 0).UTC()
	longLanguage := strings.Repeat("a", maximumStoredCandidateLanguageBytes) + "i"
	documents := []documentstore.Document{
		{
			NormalizedURL: "https://upgrade.invalid/peer",
			Title:         "amber lantern",
			Language:      "en",
			FirstSeenAt:   seen,
		},
		{
			NormalizedURL: "https://upgrade.invalid/language",
			Title:         "amber lantern",
			Language:      longLanguage,
		},
		{NormalizedURL: "https://upgrade.invalid/current", Title: "amber lantern", Language: "en"},
	}
	index := newFilterUpgradeFixture(t, documents[:2])
	directory := index.documents.(*fakeDocumentDirectory)
	directory.documents[documentID(documents[0])] = documents[0]
	directory.documents[documentID(documents[1])] = documents[1]
	directory.documents[documentID(documents[2])] = documents[2]
	legacyPeer := documents[0]
	legacyPeer.FirstSeenAt = time.Time{}
	legacyLanguage := documents[1]
	legacyLanguage.Language = strings.Repeat("a", maximumStoredCandidateLanguageBytes) + "İ"
	for _, document := range []documentstore.Document{legacyPeer, legacyLanguage, {
		NormalizedURL: "https://upgrade.invalid/orphan", Title: "amber lantern", Language: "en",
	}} {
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
	if err := index.Index(t.Context(), documents[2]); err != nil {
		t.Fatal(err)
	}
	before := directory.loads
	if _, err := index.upgradeBleveFilters(t.Context(), nil, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if got := directory.loads - before; got != 3 {
		t.Fatalf("upgrade document reads = %d, want two legacy entries and one orphan", got)
	}
	reference, err := NewBleveDiskIndex(
		t.Context(),
		filepath.Join(t.TempDir(), "reference.bleve"),
		newFakeDocumentDirectory(documents...),
		&fakeStoredDocuments{documents: documents},
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reference.Close() })
	for _, document := range documents {
		id := documentID(document)
		got, err := diskShard(index.shards, id).Document(id)
		if err != nil || got == nil {
			t.Fatalf("upgraded document %q = %v, %v", id, got, err)
		}
		want, err := diskShard(reference.shards, id).Document(id)
		if err != nil || want == nil ||
			filterUpgradeCandidate(got) != filterUpgradeCandidate(want) {
			t.Fatalf(
				"upgraded candidate %q = %q, want %q, error %v",
				id,
				filterUpgradeCandidate(got),
				filterUpgradeCandidate(want),
				err,
			)
		}
	}
	orphan, err := diskShard(
		index.shards,
		"https://upgrade.invalid/orphan",
	).Document("https://upgrade.invalid/orphan")
	if err != nil || orphan != nil {
		t.Fatalf("orphan after upgrade = %v, %v", orphan, err)
	}
	requests := []SearchRequest{
		{Query: "amber lantern", MaxResults: 4, Language: "en", MinFirstSeen: seen},
		{Query: "amber lantern", MaxResults: 4, Language: longLanguage},
	}
	for _, request := range requests {
		got, err := index.Search(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		want, err := reference.Search(t.Context(), request)
		if err != nil || fmt.Sprint(got.Results) != fmt.Sprint(want.Results) ||
			got.Total != want.Total {
			t.Fatalf("request=%#v upgraded=%#v reference=%#v error=%v", request, got, want, err)
		}
	}
}

func filterUpgradeCandidate(document bleveindex.Document) string {
	if document == nil {
		return ""
	}
	var candidate string
	document.VisitFields(func(field bleveindex.Field) {
		if field.Name() == storedCandidateField {
			candidate = string(field.Value())
		}
	})
	return candidate
}

type observedUpgradeDirectory struct {
	documentstore.DocumentDirectory
	read chan struct{}
	once sync.Once
}

func (directory *observedUpgradeDirectory) Document(
	ctx context.Context,
	id string,
) (documentstore.Document, bool, error) {
	directory.once.Do(func() { close(directory.read) })
	return directory.DocumentDirectory.Document(ctx, id)
}

func TestBleveFilterUpgradeCompletesDuringInboundAnchorRefresh(t *testing.T) {
	storage, err := memvault.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	directory, receiver, err := documentstore.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	document := documentstore.Document{
		NormalizedURL: "https://upgrade.invalid/anchor-target",
		Title:         "amber lantern",
		Language:      "en",
	}
	if _, err := receiver.Receive(t.Context(), []documentstore.Document{document}); err != nil {
		t.Fatal(err)
	}
	index := newFilterUpgradeFixture(t, []documentstore.Document{document})
	observed := &observedUpgradeDirectory{DocumentDirectory: directory, read: make(chan struct{})}
	index.documents = observed
	_, err = receiver.(documentstore.OutboundAnchorDocumentReplacer).ReplaceOutboundAnchorDocuments(
		t.Context(),
		[]documentstore.OutboundAnchorSet{{
			SourceURL: "https://upgrade.invalid/anchor-source",
			Anchors: []documentstore.OutboundAnchor{{
				TargetURL: document.NormalizedURL,
				Text:      "amber",
			}},
		}},
	)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	refreshEntered := make(chan struct{})
	startIndex := make(chan struct{})
	refreshDone := make(chan error, 1)
	go func() {
		_, err := receiver.(documentstore.InboundAnchorDocumentRefresher).RefreshInboundAnchorDocuments(
			ctx,
			1,
			func(documents []documentstore.Document) error {
				close(refreshEntered)
				<-startIndex
				return index.IndexBatch(ctx, documents)
			},
		)
		refreshDone <- err
	}()
	<-refreshEntered
	upgradeDone := make(chan error, 1)
	go func() {
		_, _, err := testUpgradeBleveFilterBatch(index, ctx, []string{document.NormalizedURL})
		upgradeDone <- err
	}()
	<-observed.read
	close(startIndex)
	select {
	case err := <-refreshDone:
		if err != nil {
			t.Errorf("refresh: %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Error("refresh blocked behind the upgrade")
		cancel()
		<-refreshDone
	}
	if err := <-upgradeDone; err != nil {
		t.Errorf("upgrade: %v", err)
	}
	stored, found, err := directory.Document(t.Context(), document.NormalizedURL)
	if err != nil || !found || len(stored.Inlinks) != 1 {
		t.Fatalf("refreshed stored document = %#v, %t, %v", stored, found, err)
	}
	indexed, err := newBleveFilterDocument(stored)
	if err != nil {
		t.Fatal(err)
	}
	held, err := diskShard(index.shards, document.NormalizedURL).Document(document.NormalizedURL)
	if err != nil || filterUpgradeCandidate(held) != indexed.Candidate {
		t.Fatalf(
			"refreshed indexed candidate = %q, want %q, error %v",
			filterUpgradeCandidate(held),
			indexed.Candidate,
			err,
		)
	}
}

func TestBleveFilterUpgradeDoesNotDeleteFirstPendingIndexWrite(t *testing.T) {
	document := documentstore.Document{
		NormalizedURL: "https://upgrade.invalid/pending",
		Title:         "amber lantern",
	}
	index := newFilterUpgradeFixture(t, nil)
	index.documents.(*fakeDocumentDirectory).documents[documentID(document)] = document
	if _, err := index.upgradeBleveFilters(t.Context(), nil, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := index.Index(t.Context(), document); err != nil {
		t.Fatal(err)
	}
	held, err := diskShard(index.shards, documentID(document)).Document(documentID(document))
	if err != nil || held == nil {
		t.Fatalf("pending first index write = %v, %v", held, err)
	}
}

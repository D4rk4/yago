package searchindex

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blevesearch/bleve/v2"
	bleveindex "github.com/blevesearch/bleve_index_api"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func TestBleveFilterUpgradeMatchesRebuild(t *testing.T) {
	seen := time.Unix(1_700_000_000, 0).UTC()
	longLanguage := strings.Repeat("a", maximumStoredCandidateLanguageBytes) + "i"
	documents := make([]documentstore.Document, 0, 3+len(filterParityDocuments()))
	documents = append(
		documents,
		documentstore.Document{
			NormalizedURL: "https://upgrade.invalid/peer", Title: "amber lantern",
			Language: "en", FirstSeenAt: seen,
		},
		documentstore.Document{
			NormalizedURL: "https://upgrade.invalid/language",
			Title:         "amber lantern",
			Language:      longLanguage,
		},
		documentstore.Document{
			NormalizedURL: "https://upgrade.invalid/current",
			Title:         "amber lantern",
			Language:      "en",
		},
	)
	documents = append(documents, filterParityDocuments()...)
	index := newFilterUpgradeShardedFixture(t, documents[:2], diskShardCount)
	directory := index.documents.(*fakeDocumentDirectory)
	for _, document := range documents {
		directory.documents[documentID(document)] = document
	}
	legacyPeer := documents[0]
	legacyPeer.FirstSeenAt = time.Time{}
	legacyLanguage := documents[1]
	legacyLanguage.Language = strings.Repeat("a", maximumStoredCandidateLanguageBytes) + "İ"
	legacyDocuments := append(
		[]documentstore.Document{legacyPeer, legacyLanguage},
		documents[3:]...)
	legacyDocuments = append(legacyDocuments, documentstore.Document{
		NormalizedURL: "https://upgrade.invalid/orphan", Title: "amber lantern", Language: "en",
	})
	for _, document := range legacyDocuments {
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
	if got := directory.loads - before; got != len(documents) {
		t.Fatalf("upgrade document reads = %d, want %d", got, len(documents))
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
	ids := make([]string, len(documents))
	for position, document := range documents {
		ids[position] = documentID(document)
	}
	assertFilterUpgradeMatchesRebuild(t, index, reference, ids)
	assertFilterUpgradeOrphanRemoved(t, index)
	assertFilterUpgradeSearchParity(t, index, reference, seen, longLanguage)
}

func assertFilterUpgradeOrphanRemoved(t *testing.T, index *BleveDiskIndex) {
	t.Helper()
	id := "https://upgrade.invalid/orphan"
	orphan, err := diskShard(index.shards, id).Document(id)
	if err != nil || orphan != nil {
		t.Fatalf("orphan after upgrade = %v, %v", orphan, err)
	}
}

func assertFilterUpgradeSearchParity(
	t *testing.T,
	index, reference *BleveDiskIndex,
	seen time.Time,
	language string,
) {
	t.Helper()
	requests := []SearchRequest{
		{Query: "amber lantern", MaxResults: 4, Language: "en", MinFirstSeen: seen},
		{Query: "amber lantern", MaxResults: 4, Language: language},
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

func TestBleveFilterUpgradeDoesNotDeleteFirstPendingIndexWrite(t *testing.T) {
	document := documentstore.Document{
		NormalizedURL: "https://upgrade.invalid/pending",
		Title:         "amber lantern",
	}
	index := newFilterUpgradeFixture(t, []documentstore.Document{document})
	directory := &synchronizedFilterDirectory{
		read: make(chan struct{}), resume: make(chan struct{}),
		presenceRead: make(chan struct{}), presenceResume: make(chan struct{}),
	}
	index.documents = directory
	index.documentPresence = directory
	upgradeDone := make(chan error, 1)
	go func() {
		_, _, err := testUpgradeBleveFilterBatch(index, t.Context(), []string{documentID(document)})
		upgradeDone <- err
	}()
	<-directory.read
	close(directory.resume)
	<-directory.presenceRead
	staged, resumeWrite := make(chan struct{}), make(chan struct{})
	previous := stageBatchDocument
	stageBatchDocument = func(
		batch *bleve.Batch, shard bleve.Index, id string,
		indexed bleveDocument, source documentstore.Document,
	) error {
		close(staged)
		<-resumeWrite
		return previous(batch, shard, id, indexed, source)
	}
	t.Cleanup(func() { stageBatchDocument = previous })
	directory.replace(document, true)
	writeDone := make(chan error, 1)
	go func() { writeDone <- index.IndexBatch(t.Context(), []documentstore.Document{document}) }()
	<-staged
	close(directory.presenceResume)
	close(resumeWrite)
	if err := <-writeDone; err != nil {
		t.Fatal(err)
	}
	if err := <-upgradeDone; err != nil {
		t.Fatal(err)
	}
	held, err := diskShard(index.shards, documentID(document)).Document(documentID(document))
	if err != nil || held == nil {
		t.Fatalf("pending first index write = %v, %v", held, err)
	}
}

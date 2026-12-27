package searchindex

import (
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func TestOldDownloadedCandidateNeedsNoIndexRewrite(t *testing.T) {
	document := batchDoc("https://example.test/old-page", "old page")
	document.ContentType = "text/html"
	document.FetchedAt = time.Unix(1, 0)
	index, err := NewBleveDiskIndex(
		t.Context(),
		t.TempDir(),
		newFakeDocumentDirectory(document),
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = index.Close() }()
	indexed, err := bleveDocumentFromStore(document)
	if err != nil {
		t.Fatal(err)
	}
	legacy := indexed
	oldProjection := newStoredCandidateProjection(document)
	oldProjection.Origin = ""
	oldProjection.PeerIdentities = nil
	legacy.Candidate = ""
	oldProjection.IndexedForm = indexedFormIdentity(legacy)
	legacy.Candidate, err = encodeStoredCandidateProjection(oldProjection)
	if err != nil {
		t.Fatal(err)
	}
	shard := observeDocumentShard(index, document.NormalizedURL)
	if err := shard.bleveIndexContract.Index(document.NormalizedURL, legacy); err != nil {
		t.Fatal(err)
	}
	if !shardHoldsIndexedForm(shard, document.NormalizedURL, indexed) {
		t.Fatal("unchanged old page candidate was not held")
	}
	if err := index.IndexBatch(
		t.Context(),
		[]documentstore.Document{document},
	); err != nil ||
		shard.writes != 0 {
		t.Fatalf("unchanged old page index writes = %d, error = %v", shard.writes, err)
	}
	document.Title = "new page"
	if err := index.IndexBatch(
		t.Context(),
		[]documentstore.Document{document},
	); err != nil ||
		shard.writes != 1 {
		t.Fatalf("changed page index writes = %d, error = %v", shard.writes, err)
	}
}

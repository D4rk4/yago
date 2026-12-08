package searchindex

import (
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func TestCachedSearchIndexKeepsEntriesAfterUnchangedWrites(t *testing.T) {
	document := batchDoc("https://example.org/steady", "steady")
	cache, _ := cachedDiskIndexWithDocument(t, document)
	if err := cache.Index(t.Context(), document); err != nil {
		t.Fatalf("index unchanged: %v", err)
	}
	if err := cache.IndexBatch(t.Context(), []documentstore.Document{document}); err != nil {
		t.Fatalf("index unchanged batch: %v", err)
	}
	if cache.generation != 0 || len(cache.entries) != 1 {
		t.Fatalf(
			"unchanged writes reset cache: generation=%d entries=%d",
			cache.generation,
			len(cache.entries),
		)
	}
}

func TestCachedSearchIndexInvalidatesAfterAttemptedWrites(t *testing.T) {
	tests := []struct {
		name  string
		write func(*CachedSearchIndex, documentstore.Document) error
	}{
		{"index", func(cache *CachedSearchIndex, document documentstore.Document) error {
			document.Title = "replacement"
			return cache.Index(t.Context(), document)
		}},
		{"batch", func(cache *CachedSearchIndex, document documentstore.Document) error {
			document.Title = "replacement"
			return cache.IndexBatch(t.Context(), []documentstore.Document{document})
		}},
		{"delete", func(cache *CachedSearchIndex, document documentstore.Document) error {
			return cache.Delete(t.Context(), document.NormalizedURL)
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			document := batchDoc("https://example.org/changing", "changing")
			cache, _ := cachedDiskIndexWithDocument(t, document)
			if err := test.write(cache, document); err != nil {
				t.Fatalf("write: %v", err)
			}
			if cache.generation != 1 || len(cache.entries) != 0 {
				t.Fatalf(
					"changed write kept cache: generation=%d entries=%d",
					cache.generation,
					len(cache.entries),
				)
			}
		})
	}
}

func TestCachedSearchIndexInvalidatesAfterFailedWriteAttempt(t *testing.T) {
	document := batchDoc("https://example.org/partial", "partial")
	cache, index := cachedDiskIndexWithDocument(t, document)
	observeDocumentShard(index, document.NormalizedURL).writeFailure = true
	document.Title = "replacement"
	if err := cache.IndexBatch(t.Context(), []documentstore.Document{document}); err == nil {
		t.Fatal("failed batch reported success")
	}
	if cache.generation != 1 || len(cache.entries) != 0 {
		t.Fatalf(
			"failed write attempt kept cache: generation=%d entries=%d",
			cache.generation,
			len(cache.entries),
		)
	}
}

func cachedDiskIndexWithDocument(
	t *testing.T,
	document documentstore.Document,
) (*CachedSearchIndex, *BleveDiskIndex) {
	t.Helper()
	index, err := NewBleveDiskIndex(
		t.Context(),
		t.TempDir(),
		newFakeDocumentDirectory(document),
		nil,
	)
	if err != nil {
		t.Fatalf("open index: %v", err)
	}
	t.Cleanup(func() { _ = index.Close() })
	if err := index.Index(t.Context(), document); err != nil {
		t.Fatalf("seed index: %v", err)
	}
	cache := NewCachedSearchIndex(index, 4)
	if _, err := cache.Search(
		t.Context(),
		SearchRequest{Query: document.Title, MaxResults: 1},
	); err != nil {
		t.Fatalf("seed cache: %v", err)
	}
	if len(cache.entries) != 1 {
		t.Fatalf("seed cache entries = %d, want 1", len(cache.entries))
	}

	return cache, index
}

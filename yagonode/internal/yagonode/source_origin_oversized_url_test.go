package yagonode

import (
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
)

func assertCachedOriginURLs(
	t *testing.T,
	directory documentstore.DocumentDirectory,
	rows []searchcore.Result,
	want bool,
) {
	t.Helper()
	for _, row := range rows {
		_, found, err := directory.Document(t.Context(), row.URL)
		if err != nil || found != want {
			t.Errorf(
				"stored URL bytes = %d, found = %t, want %t, error = %v",
				len(row.URL),
				found,
				want,
				err,
			)
		}
	}
}

func assertCachedOriginCount(t *testing.T, index *searchindex.BleveMemoryIndex, want int) {
	t.Helper()
	results, err := index.Search(
		t.Context(),
		searchindex.SearchRequest{Query: "amber", MaxResults: 10},
	)
	if err != nil || results.Total != want || len(results.Results) != want {
		t.Fatalf("index results = %#v, want %d, error = %v", results, want, err)
	}
}

func TestRemoteCacheRejectsBatchWithOversizedURL(t *testing.T) {
	cache, index, directory := newRoundTripCache(t)
	prefix := "https://example.test/"
	atLimit := prefix + strings.Repeat("a", yagomodel.MaximumURLIdentityBytes-len(prefix))
	oversized := prefix + strings.Repeat("b", yagomodel.MaximumURLIdentityBytes+1-len(prefix))
	rows := []searchcore.Result{
		{URL: prefix + "first", Title: "First", Snippet: "amber", Source: searchcore.SourceRemote},
		{URL: oversized, Title: "Oversized", Snippet: "amber", Source: searchcore.SourceRemote},
		{URL: atLimit, Title: "At limit", Snippet: "amber", Source: searchcore.SourceRemote},
	}
	cache.store(t.Context(), rows)
	assertCachedOriginURLs(t, directory, rows, false)
	assertCachedOriginCount(t, index, 0)

	cache.store(t.Context(), []searchcore.Result{rows[0], rows[2]})
	assertCachedOriginURLs(t, directory, rows[:1], true)
	assertCachedOriginURLs(t, directory, rows[1:2], false)
	assertCachedOriginURLs(t, directory, rows[2:], true)
	assertCachedOriginCount(t, index, 2)
}

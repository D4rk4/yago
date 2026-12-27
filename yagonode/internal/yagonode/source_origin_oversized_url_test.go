package yagonode

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/boltvault"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
	"github.com/D4rk4/yago/yagonode/internal/vault"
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

func TestRemoteCacheSkipsOversizedURLWithoutBlockingOtherRows(t *testing.T) {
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
	assertCachedOriginURLs(t, directory, rows[:1], true)
	assertCachedOriginURLs(t, directory, rows[1:2], false)
	assertCachedOriginURLs(t, directory, rows[2:], true)
	assertCachedOriginCount(t, index, 2)
}

func TestRemoteCacheSkipsPaddedOversizedURL(t *testing.T) {
	cache, index, directory := newRoundTripCache(t)
	prefix := "https://example.test/"
	atLimit := prefix + strings.Repeat("a", yagomodel.MaximumURLIdentityBytes-len(prefix))
	padded := atLimit + " "
	rows := []searchcore.Result{
		{URL: padded, Title: "Oversized", Snippet: "amber", Source: searchcore.SourceRemote},
		{URL: prefix + "valid", Title: "Valid", Snippet: "amber", Source: searchcore.SourceRemote},
	}
	cache.store(t.Context(), rows)
	assertCachedOriginURLs(t, directory, rows[:1], false)
	assertCachedOriginURLs(t, directory, rows[1:], true)
	assertCachedOriginCount(t, index, 1)

	control := searchcore.Result{
		URL: atLimit, Title: "At limit", Snippet: "amber", Source: searchcore.SourceRemote,
	}
	cache.store(t.Context(), []searchcore.Result{control})
	assertCachedOriginURLs(t, directory, []searchcore.Result{control}, true)
	assertCachedOriginCount(t, index, 2)
}

func TestRemoteCacheKeepsLegacyOversizedRecordAndStoresValidRow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "documents.db")
	storage, err := boltvault.Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := vault.RegisterKeyspace(
		storage, vault.Name("documents"), vault.JSONCodec[documentstore.Document]{},
	)
	if err != nil {
		t.Fatal(err)
	}
	prefix := "https://example.test/"
	oversized := prefix + strings.Repeat("x", yagomodel.MaximumURLIdentityBytes+1-len(prefix))
	old := documentstore.Document{
		NormalizedURL: oversized,
		CanonicalURL:  oversized,
		Title:         "old title",
		ExtractedText: "old text",
	}
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		return legacy.Put(tx, vault.Key(oversized), old)
	}); err != nil {
		t.Fatal(err)
	}
	if err := storage.Close(); err != nil {
		t.Fatal(err)
	}
	storage, err = boltvault.Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = storage.Close() }()
	directory, receiver, err := documentstore.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	index, err := searchindex.NewBleveMemoryIndex(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	cache := remoteIndexCache{
		directory: directory,
		receiver:  receiver,
		index:     index,
		now:       func() time.Time { return time.Unix(1, 0) },
	}
	valid := searchcore.Result{
		URL: prefix + "valid", Title: "valid", Snippet: "amber", Source: searchcore.SourceRemote,
	}
	cache.store(t.Context(), []searchcore.Result{
		valid,
		{URL: oversized, Title: "replacement", Snippet: "amber", Source: searchcore.SourceRemote},
	})
	stored, found, err := directory.Document(t.Context(), oversized)
	if err != nil || !found || stored.Title != old.Title ||
		stored.ExtractedText != old.ExtractedText {
		t.Errorf("legacy record = %#v, found = %t, error = %v", stored, found, err)
	}
	assertCachedOriginURLs(t, directory, []searchcore.Result{valid}, true)
	assertCachedOriginCount(t, index, 1)
}

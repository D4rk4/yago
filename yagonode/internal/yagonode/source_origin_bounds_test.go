package yagonode

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
)

func TestRemoteCacheBoundsStableSupplierIdentities(t *testing.T) {
	cache, index, directory := newRoundTripCache(t)
	identities := []string{
		"seed:anonymous",
		"hash:",
		"address:",
		"hash:AAAAAAAAAAAA",
		"hash:AAAAAAAAAAAA",
	}
	for index := 0; index < 70; index++ {
		identities = append(identities, fmt.Sprintf("address:peer-%03d.example:8090", index))
	}
	identities = append(identities, "address:"+strings.Repeat("a", 250)+":8090")
	encoded, err := json.Marshal(map[string]any{"PeerIdentities": identities})
	if err != nil {
		t.Fatal(err)
	}
	row := searchcore.Result{
		URL:     "https://example.test/bounded",
		Title:   "Bounded",
		Snippet: "amber unique",
		Source:  searchcore.SourceRemote,
	}
	if err := json.Unmarshal(encoded, &row); err != nil {
		t.Fatal(err)
	}
	cache.store(t.Context(), []searchcore.Result{row})
	stored, found, err := directory.Document(t.Context(), row.URL)
	if err != nil || !found {
		t.Fatalf("stored = %t, %v", found, err)
	}
	indexed, err := index.Search(
		t.Context(),
		searchindex.SearchRequest{Query: "amber", MaxResults: 10},
	)
	if err != nil || len(indexed.Results) != 1 {
		t.Fatalf("indexed = %#v, %v", indexed, err)
	}
	storedJSON, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	indexedJSON, err := json.Marshal(indexed.Results[0])
	if err != nil {
		t.Fatal(err)
	}
	var storedFields, indexedFields struct {
		Origin         string
		PeerIdentities []string
	}
	if err := json.Unmarshal(storedJSON, &storedFields); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(indexedJSON, &indexedFields); err != nil {
		t.Fatal(err)
	}
	if storedFields.Origin != "peer" || len(storedFields.PeerIdentities) != 64 ||
		storedFields.PeerIdentities[0] != "hash:AAAAAAAAAAAA" ||
		!slices.Equal(
			storedFields.PeerIdentities,
			indexedFields.PeerIdentities,
		) || indexedFields.Origin != storedFields.Origin {
		t.Fatalf("stored fields = %#v, indexed fields = %#v", storedFields, indexedFields)
	}

	assertAnonymousRemoteOrigin(t, cache, directory, row)
}

func assertAnonymousRemoteOrigin(
	t *testing.T,
	cache remoteIndexCache,
	directory documentstore.DocumentDirectory,
	row searchcore.Result,
) {
	t.Helper()
	row.URL = "https://example.test/anonymous"
	row.Snippet = "violet unique"
	if err := json.Unmarshal(
		[]byte(`{"PeerIdentities":["seed:anonymous","hash:","address:"]}`),
		&row,
	); err != nil {
		t.Fatal(err)
	}
	cache.store(t.Context(), []searchcore.Result{row})
	stored, found, err := directory.Document(t.Context(), row.URL)
	if err != nil || !found {
		t.Fatalf("anonymous stored = %t, %v", found, err)
	}
	storedJSON, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	var storedFields struct {
		Origin         string
		PeerIdentities []string
	}
	if err := json.Unmarshal(storedJSON, &storedFields); err != nil {
		t.Fatal(err)
	}
	if storedFields.Origin != "" || len(storedFields.PeerIdentities) != 0 {
		t.Fatalf("anonymous origin = %#v", storedFields)
	}
}

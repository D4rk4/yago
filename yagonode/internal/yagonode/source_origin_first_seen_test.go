package yagonode

import (
	"testing"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/memvault"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
	"github.com/D4rk4/yago/yagonode/internal/searchlocal"
	"github.com/D4rk4/yago/yagonode/internal/tavilyapi"
)

func TestSearchFirstSeenWindowKeepsStoredPeerCopyWithLiveAnswer(t *testing.T) {
	vault, err := memvault.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = vault.Close() }()
	directory, receiver, err := documentstore.Open(vault)
	if err != nil {
		t.Fatal(err)
	}
	index, err := searchindex.NewBleveMemoryIndex(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	url := "https://example.test/amber"
	document := documentstore.Document{
		NormalizedURL: url, CanonicalURL: url, Title: "amber stored title",
		ExtractedText: "amber stored text", IndexedAt: time.Date(2026, 7, 10, 0, 0, 0, 0, time.UTC),
		Origin: documentstore.ContentOriginPeer, PeerIdentities: []string{"hash:AAAAAAAAAAAA"},
	}
	receipt, err := receiver.Receive(t.Context(), []documentstore.Document{document})
	if err != nil || len(receipt.CommittedDocuments) != 1 {
		t.Fatalf("receipt = %#v, error = %v", receipt, err)
	}
	if err := index.Index(t.Context(), receipt.CommittedDocuments[0]); err != nil {
		t.Fatal(err)
	}
	hash, err := yagomodel.HashURL(url)
	if err != nil {
		t.Fatal(err)
	}
	live := searchcore.Result{
		URL: url, URLHash: hash.String(), Title: "amber live title", Snippet: "amber live text",
		Source: searchcore.SourceRemote, PeerIdentities: []string{"hash:AAAAAAAAAAAA"},
	}
	for _, tc := range []struct {
		name string
		peer searchcore.Searcher
	}{
		{name: "local only"},
		{name: "same peer answers", peer: firstSeenLivePeer{row: live}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint := tavilyapi.NewSearchEndpointWithAccess(
				searchcore.NewFederatedSearcher(searchlocal.NewSearcher(index), tc.peer),
				directory,
				tavilyapi.SearchAccessPolicy{BearerToken: "origin-integration-key"},
			)
			response := requestOriginSearch(t, endpoint,
				`{"query":"amber","first_seen_start":"2026-07-01","first_seen_end":"2026-07-31"}`,
			)
			if len(response.Results) != 1 || response.Results[0].URL != url ||
				response.Results[0].Title != document.Title {
				t.Fatalf("results = %#v, want the stored peer copy", response.Results)
			}
		})
	}
}

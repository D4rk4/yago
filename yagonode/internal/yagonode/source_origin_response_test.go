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

func originResponseEndpoint(
	t *testing.T,
	origin string,
	fetched time.Time,
) *tavilyapi.SearchResponse {
	t.Helper()
	storage, err := memvault.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	directory, receiver, err := documentstore.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	index, err := searchindex.NewBleveMemoryIndex(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	url := "https://example.test/amber"
	document := documentstore.Document{
		NormalizedURL: url, CanonicalURL: url, Title: "amber stored title",
		ExtractedText: "amber stored text", IndexedAt: time.Unix(1, 0),
		FetchedAt: fetched, Origin: origin,
	}
	if origin == documentstore.ContentOriginPeer {
		document.PeerIdentities = []string{"hash:AAAAAAAAAAAA"}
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
	endpoint := tavilyapi.NewSearchEndpointWithAccess(
		searchcore.NewFederatedSearcher(
			searchlocal.NewSearcher(index),
			firstSeenLivePeer{row: live},
		),
		directory,
		tavilyapi.SearchAccessPolicy{BearerToken: "origin-integration-key"},
	)
	response := requestOriginSearch(t, endpoint, `{"query":"amber","include_raw_content":"text"}`)
	return &response
}

func TestSearchDisplaysSelectedLivePeerText(t *testing.T) {
	for _, tc := range []struct {
		name      string
		origin    string
		fetched   time.Time
		wantTitle string
		wantText  string
	}{
		{"peer copy", documentstore.ContentOriginPeer, time.Time{}, "amber live title", "amber live text"},
		{"downloaded page", documentstore.ContentOriginPage, time.Unix(2, 0), "amber stored title", "amber stored text"},
		{"unknown origin", "", time.Time{}, "amber stored title", "amber stored text"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := originResponseEndpoint(t, tc.origin, tc.fetched)
			if len(response.Results) != 1 {
				t.Fatalf("results = %#v", response.Results)
			}
			result := response.Results[0]
			if result.Title != tc.wantTitle || result.Content != tc.wantText ||
				result.RawContent == nil || *result.RawContent != "amber stored text" {
				t.Errorf("result = %#v, want title %q, content %q, and stored raw content",
					result, tc.wantTitle, tc.wantText)
			}
		})
	}
}

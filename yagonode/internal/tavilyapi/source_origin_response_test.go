package tavilyapi

import (
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func TestSearchKeepsLiveTextForPeerCopy(t *testing.T) {
	endpoint, _, documents := richSearchEndpoint()
	url := "https://example.test/amber"
	documents.rows[url] = documentstore.Document{
		Title:          "stored title",
		ExtractedText:  "stored text",
		Origin:         documentstore.ContentOriginPeer,
		PeerIdentities: []string{"hash:AAAAAAAAAAAA"},
	}
	result, _, included, err := endpoint.responseResult(
		t.Context(),
		SearchRequest{IncludeRawContent: "text"},
		searchcore.Request{},
		searchcore.Result{
			URL:     url,
			Title:   "live title",
			Snippet: "live text",
			Source:  searchcore.SourceRemote,
		},
	)
	if err != nil || !included || result.Title != "live title" || result.Content != "live text" ||
		result.RawContent == nil || *result.RawContent != "stored text" {
		t.Fatalf("result = %#v, included = %t, error = %v", result, included, err)
	}
}

func TestSearchKeepsStoredTextForLocallySelectedPeerCopy(t *testing.T) {
	endpoint, _, documents := richSearchEndpoint()
	url := "https://example.test/amber"
	documents.rows[url] = documentstore.Document{
		Title:          "stored title",
		ExtractedText:  "stored text",
		Origin:         documentstore.ContentOriginPeer,
		PeerIdentities: []string{"hash:AAAAAAAAAAAA"},
	}
	result, _, included, err := endpoint.responseResult(
		t.Context(),
		SearchRequest{},
		searchcore.Request{},
		searchcore.Result{
			URL:     url,
			Title:   "local metadata",
			Snippet: "local snippet",
			Source:  searchcore.SourceGlobal,
		},
	)
	if err != nil || !included || result.Title != "stored title" ||
		result.Content != "stored text" {
		t.Fatalf("result = %#v, included = %t, error = %v", result, included, err)
	}
}

package searchlocal

import (
	"slices"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func TestSymbolLiteralRejectsLongerSymbolRuns(t *testing.T) {
	documents := []documentstore.Document{
		{NormalizedURL: "https://example.test/one", Title: "C# tutorial", ExtractedText: "C# tutorial"},
		{NormalizedURL: "https://example.test/two", Title: "C## tutorial", ExtractedText: "C## tutorial"},
		{NormalizedURL: "https://example.test/three", Title: "C++ tutorial", ExtractedText: "C++ tutorial"},
		{NormalizedURL: "https://example.test/four", Title: "C+++ tutorial", ExtractedText: "C+++ tutorial"},
	}
	for _, backend := range []string{"memory", "disk"} {
		t.Run(backend, func(t *testing.T) {
			index := queryMeaningIndex(t, backend, documents)
			for _, test := range []struct {
				query string
				want  string
			}{
				{"C# tutorial", "https://example.test/one"},
				{"C++ tutorial", "https://example.test/three"},
			} {
				request, err := searchcore.ParsePublicRequest(searchcore.Request{Query: test.query, Limit: 10})
				if err != nil {
					t.Fatal(err)
				}
				response, err := NewSearcher(index).Search(t.Context(), request)
				if err != nil {
					t.Fatal(err)
				}
				urls := make([]string, len(response.Results))
				for i, result := range response.Results {
					urls[i] = result.URL
				}
				if !slices.Equal(urls, []string{test.want}) {
					t.Errorf("query %q returned %q, want %q", test.query, urls, test.want)
				}
			}
		})
	}
}

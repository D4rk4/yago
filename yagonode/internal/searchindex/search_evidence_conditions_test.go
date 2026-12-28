package searchindex

import (
	"slices"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func TestSearchEvidenceRefusesAPageThatNoLongerSatisfiesTheConditions(t *testing.T) {
	documents := []documentstore.Document{
		{NormalizedURL: "https://example.test/kept", ExtractedText: "the amber lantern remains"},
		{NormalizedURL: "https://example.test/apart", ExtractedText: "amber light and lantern"},
		{NormalizedURL: "https://example.test/excluded", ExtractedText: "amber lantern blue glass"},
	}
	candidates := make([]SearchResult, len(documents))
	for position, document := range documents {
		candidates[position] = SearchResult{DocumentID: document.NormalizedURL, Score: 1}
	}
	for backend, index := range memoryAndDiskIndexes(t, documents) {
		for _, test := range []struct {
			name    string
			request SearchRequest
			want    []string
		}{
			{"without conditions", SearchRequest{}, []string{"kept", "apart", "excluded"}},
			{"with conditions", SearchRequest{
				RequiredPhrases: []string{"amber lantern"}, ExcludedPhrases: []string{"blue glass"},
			}, []string{"kept"}},
		} {
			t.Run(backend+"/"+test.name, func(t *testing.T) {
				test.request.Query = "amber lantern"
				test.request.Terms = []string{"amber", "lantern"}
				rows, err := index.(SearchEvidenceSource).SearchEvidence(
					t.Context(), test.request, slices.Clone(candidates),
				)
				if err != nil {
					t.Fatal(err)
				}
				var pages []string
				for _, row := range rows {
					pages = append(pages, row.DocumentID[len("https://example.test/"):])
				}
				if !slices.Equal(pages, test.want) {
					t.Fatalf("pages = %q, want %q", pages, test.want)
				}
			})
		}
	}
}

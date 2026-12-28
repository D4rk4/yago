package searchindex

import (
	"slices"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func TestHostFacetCountsBothSpellingsOfAnInternationalHostOnce(t *testing.T) {
	documents := []documentstore.Document{
		{NormalizedURL: "https://bücher.example/one", Title: "amber lantern"},
		{NormalizedURL: "https://xn--bcher-kva.example/two", Title: "amber lantern"},
		{NormalizedURL: "https://plain.example/three", Title: "amber lantern"},
	}
	want := []FacetTerm{
		{Term: "xn--bcher-kva.example", Count: 2},
		{Term: "plain.example", Count: 1},
	}
	for backend, index := range memoryAndDiskIndexes(t, documents) {
		t.Run(backend, func(t *testing.T) {
			set, err := index.Search(t.Context(), SearchRequest{
				Query: "amber lantern", MaxResults: 10, WithFacets: true,
			})
			if err != nil || len(set.Facets) == 0 || set.Facets[0].Name != "host" ||
				!slices.Equal(set.Facets[0].Terms, want) {
				t.Fatalf("facets = %+v, error = %v", set.Facets, err)
			}
		})
	}
}

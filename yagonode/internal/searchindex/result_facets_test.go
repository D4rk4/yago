package searchindex

import (
	"reflect"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func TestResultFacetsEqualTheFacetsOfTheIndex(t *testing.T) {
	published := time.Date(2026, time.May, 4, 23, 30, 0, 0, time.FixedZone("east", 3600))
	documents := []documentstore.Document{
		{
			NormalizedURL: "https://One.example.test/guide.pdf", Title: "amber lantern",
			Language: "EN", ContentType: "application/pdf",
			Metadata:    map[string]string{"author": "Synthetic Author"},
			PublishedAt: published, DateConfidence: 0.4,
		},
		{
			NormalizedURL: "http://two.example.test/page", Title: "amber lantern",
			Language: "de", ContentType: "text/html; charset=utf-8",
			ModifiedAt: published, ContentChangedAt: published, DateConfidence: 1,
		},
		{
			NormalizedURL: "https://two.example.test/undated", Title: "amber lantern",
			PublishedAt: published,
		},
	}
	for backend, index := range memoryAndDiskIndexes(t, documents) {
		t.Run(backend, func(t *testing.T) {
			set, err := index.Search(t.Context(), SearchRequest{
				Query: "amber lantern", MaxResults: 10, WithFacets: true,
			})
			if err != nil || len(set.Results) != len(documents) || len(set.Facets) != 6 {
				t.Fatalf("results = %d, facets = %v, error = %v", len(set.Results), set.Facets, err)
			}
			if got := ResultFacets(set.Results); !reflect.DeepEqual(got, set.Facets) {
				t.Fatalf("result facets = %v, index facets = %v", got, set.Facets)
			}
		})
	}
	if got := ResultFacets(nil); len(got) != 0 {
		t.Fatalf("facets of no rows = %v", got)
	}
}

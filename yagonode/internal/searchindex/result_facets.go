package searchindex

import "github.com/D4rk4/yago/yagonode/internal/documentstore"

func ResultFacets(results []SearchResult) []FacetGroup {
	facets := newFacetCollector(true)
	for _, result := range results {
		facets.observe(documentstore.Document{
			NormalizedURL:  result.URL,
			Language:       result.Language,
			ContentType:    result.ContentType,
			Metadata:       map[string]string{"author": result.Author},
			PublishedAt:    result.PublishedDate,
			DateConfidence: 1,
		})
	}

	return facets.groups()
}

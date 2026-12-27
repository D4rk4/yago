package searchlocal

import (
	"slices"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func TestSiteConditionsNormalizeDocumentRootDot(t *testing.T) {
	documents := []documentstore.Document{
		{
			NormalizedURL: "https://example.test/one",
			Title:         "domain marker",
			ExtractedText: "domain marker",
		},
		{
			NormalizedURL: "https://EXAMPLE.TEST./two",
			Title:         "domain marker",
			ExtractedText: "domain marker",
		},
		{
			NormalizedURL: "https://other.test/three",
			Title:         "domain marker",
			ExtractedText: "domain marker",
		},
	}
	for _, backend := range []string{"memory", "disk"} {
		t.Run(backend, func(t *testing.T) {
			index := queryMeaningIndex(t, backend, documents)
			for _, test := range []struct {
				query string
				want  []string
			}{
				{"domain marker -site:example.test", []string{"https://other.test/three"}},
				{"domain marker site:example.test", []string{"https://EXAMPLE.TEST./two", "https://example.test/one"}},
				{"domain marker site:example.test -site:www.example.test", nil},
			} {
				urls := queryMeaningURLs(t, index, test.query)
				slices.Sort(urls)
				if !slices.Equal(urls, test.want) {
					t.Errorf("query %q returned %q, want %q", test.query, urls, test.want)
				}
			}
		})
	}
}

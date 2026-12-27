package publicportal

import (
	"fmt"
	"strings"
	"testing"
)

func TestPortalLowerBoundFullPageOffersNext(t *testing.T) {
	results := make([]SearchResult, portalPageSize)
	for index := range results {
		results[index] = SearchResult{
			Title: fmt.Sprintf("result-%d", index),
			URL:   fmt.Sprintf("https://example.test/%d", index),
		}
	}
	for _, test := range []struct {
		name       string
		lowerBound bool
		exhausted  bool
		results    []SearchResult
		wantNext   bool
	}{
		{"open full page", true, false, results, true},
		{"exact last page", false, true, results, false},
		{"open short page", true, false, results[:9], false},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := &fakeSource{results: SearchResults{
				Query:        "amber",
				TotalResults: len(test.results),
				Results:      test.results,
				Availability: SearchAvailability{
					Materialized:    len(test.results),
					Exhausted:       test.exhausted,
					TotalLowerBound: test.lowerBound,
				},
			}}
			_, body := get(t, New(source, false), "/?q=amber")
			if got := strings.Contains(body, `rel="next"`); got != test.wantNext {
				t.Fatalf("next link = %t, want %t", got, test.wantNext)
			}
		})
	}
}

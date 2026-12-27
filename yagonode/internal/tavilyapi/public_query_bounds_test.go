package tavilyapi

import (
	"fmt"
	"strings"
	"testing"
)

func TestCoreRequestRejectsUnboundedQuery(t *testing.T) {
	cases := []string{
		strings.Repeat("я", 513),
		boundedQueryTerms(33),
	}
	for _, query := range cases {
		_, err := coreRequest(SearchRequest{Query: query})
		if err == nil || !isBadRequest(err) {
			t.Fatalf("query with %d runes error = %v", len([]rune(query)), err)
		}
	}
}

func TestCoreRequestPreservesQueryConditionsAndMergedLimits(t *testing.T) {
	req, err := coreRequest(SearchRequest{
		Query:          `"amber lantern" -site:blocked.example -inurl:forum`,
		ExcludeDomains: []string{"other.example"},
	})
	if err != nil || len(req.RequiredPhrases) != 1 || req.RequiredPhrases[0] != "amber lantern" ||
		len(req.ExcludedInURL) != 1 || len(req.ExcludeDomains) != 2 {
		t.Fatalf("request = %#v, error = %v", req, err)
	}
	domains := make([]string, maximumExcludeDomains)
	for index := range domains {
		domains[index] = fmt.Sprintf("domain%d.example", index)
	}
	if _, err := coreRequest(SearchRequest{Query: "amber", ExcludeDomains: domains}); err != nil {
		t.Fatalf("maximum accepted list: %v", err)
	}
	if _, err := coreRequest(
		SearchRequest{Query: "amber -site:extra.example", ExcludeDomains: domains},
	); err == nil ||
		!isBadRequest(err) {
		t.Fatalf("merged limit error = %v", err)
	}
}

func boundedQueryTerms(count int) string {
	terms := make([]string, count)
	for index := range terms {
		terms[index] = fmt.Sprintf("term%d", index)
	}

	return strings.Join(terms, " ")
}

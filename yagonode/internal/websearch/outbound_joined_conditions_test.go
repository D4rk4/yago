package websearch

import (
	"context"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

type joinedExclusionProvider struct {
	query string
}

func (provider *joinedExclusionProvider) Search(
	_ context.Context,
	query string,
	_ int,
) ([]Result, error) {
	provider.query = query
	if strings.Contains(query, "-real -time") {
		return nil, nil
	}
	return []Result{
		{URL: "https://example.test/nonadjacent", Title: "amber real guide time"},
		{URL: "https://example.test/joined", Title: "amber real-time guide"},
		{URL: "https://example.test/adjacent", Title: "amber real time guide"},
	}, nil
}

func TestWebNegativeJoinedTokenKeepsNonadjacentWords(t *testing.T) {
	provider := &joinedExclusionProvider{}
	request := searchcore.RequestWithParsedQuery(
		searchcore.Request{Query: "amber -real-time", Limit: 10},
	)
	response, err := NewParallelSearcher(
		&stubSearcher{},
		provider,
		enabled,
	).Search(t.Context(), request)
	if err != nil || provider.query != "amber -real-time" || len(response.Results) != 1 ||
		response.Results[0].URL != "https://example.test/nonadjacent" {
		t.Fatalf("query = %q, results = %+v, error = %v", provider.query, response.Results, err)
	}
}

func TestWebProviderPreservesNegativeJoinedTokens(t *testing.T) {
	for _, test := range []struct {
		query string
		want  string
	}{
		{"amber -real-time", "amber -real-time"},
		{"amber -node.js", "amber -node.js"},
		{"amber -1.2.3", "amber -1.2.3"},
		{`amber -"real-time"`, `amber -"real time"`},
		{"real-time node.js 1.2.3 -obsolete", "real time node.js 1.2.3 -obsolete"},
	} {
		t.Run(test.query, func(t *testing.T) {
			provider := &stubProvider{}
			request := searchcore.RequestWithParsedQuery(
				searchcore.Request{Query: test.query, Limit: 10},
			)
			_, err := NewParallelSearcher(
				&stubSearcher{},
				provider,
				enabled,
			).Search(t.Context(), request)
			if err != nil || provider.calls != 1 || provider.gotQuery != test.want {
				t.Fatalf(
					"outbound query = %q, calls = %d, error = %v, want %q",
					provider.gotQuery,
					provider.calls,
					err,
					test.want,
				)
			}
		})
	}
}

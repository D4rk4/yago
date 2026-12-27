package websearch

import (
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func TestWebSearchModesEnforceQueryConditions(t *testing.T) {
	for _, mode := range []struct {
		name string
		new  func(searchcore.Searcher, Provider) searchcore.Searcher
	}{
		{"always", func(primary searchcore.Searcher, provider Provider) searchcore.Searcher {
			return NewParallelSearcher(primary, provider, enabled)
		}},
		{"supplement", func(primary searchcore.Searcher, provider Provider) searchcore.Searcher {
			return NewFallbackSearcher(primary, provider, enabled)
		}},
	} {
		t.Run(mode.name, func(t *testing.T) {
			provider := &stubProvider{results: []Result{
				{URL: "https://web.example/good", Title: "amber lantern guide"},
				{URL: "https://web.example/phrase", Title: "amber lantern dark room"},
				{URL: "https://web.example/forum/item", Title: "amber lantern guide"},
				{URL: "https://web.example/separate", Title: "amber distant lantern"},
			}}
			primary := &stubSearcher{
				resp: searchcore.Response{TotalResults: 1, Results: []searchcore.Result{
					{
						URL:    "https://local.example/good",
						Title:  "amber lantern guide",
						Source: searchcore.SourceLocal,
					},
				}},
			}
			request := searchcore.RequestWithParsedQuery(searchcore.Request{
				Query: `"amber lantern" -"dark room" -inurl:forum`, Limit: 10,
			})
			response, err := mode.new(primary, provider).Search(t.Context(), request)
			if err != nil || provider.calls != 1 || primary.calls != 1 ||
				len(response.Results) != 2 {
				t.Fatalf(
					"rows=%d primary=%d provider=%d error=%v",
					len(response.Results),
					primary.calls,
					provider.calls,
					err,
				)
			}
			seen := map[string]bool{}
			for _, result := range response.Results {
				seen[result.URL] = true
			}
			if !seen["https://local.example/good"] || !seen["https://web.example/good"] {
				t.Fatalf("results = %+v", response.Results)
			}
		})
	}
}

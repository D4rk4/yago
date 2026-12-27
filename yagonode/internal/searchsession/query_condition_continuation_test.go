package searchsession

import (
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func TestContinuationSeparatesChangedQueryConditions(t *testing.T) {
	for _, tc := range []struct {
		name   string
		first  string
		second string
	}{
		{"phrase and words", `"amber lantern"`, "amber lantern"},
		{"excluded phrase", "amber lantern", `amber lantern -"dark room"`},
		{"symbol literal and bare word", "C#", "C"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inner := &shufflingSearcher{}
			searcher := WithStableWindow(inner)
			first := searchcore.RequestWithParsedQuery(
				searchcore.Request{Query: tc.first, Limit: 10},
			)
			second := searchcore.RequestWithParsedQuery(
				searchcore.Request{Query: tc.second, Limit: 10},
			)
			pageOne, err := searcher.Search(t.Context(), first)
			if err != nil || len(pageOne.Results) != 10 {
				t.Fatalf("first page rows=%d error=%v", len(pageOne.Results), err)
			}
			first.Offset = 10
			pageTwo, err := searcher.Search(t.Context(), first)
			if err != nil || inner.calls != 1 || len(pageTwo.Results) != 10 ||
				pageTwo.Results[0].Title != "call1-result10" {
				t.Fatalf(
					"same condition calls=%d rows=%d error=%v",
					inner.calls,
					len(pageTwo.Results),
					err,
				)
			}
			second.Offset = 10
			changed, err := searcher.Search(t.Context(), second)
			if err != nil || inner.calls != 2 || len(changed.Results) != 10 ||
				changed.Results[0].Title != "call2-result10" {
				t.Fatalf(
					"changed condition calls=%d rows=%d error=%v",
					inner.calls,
					len(changed.Results),
					err,
				)
			}
			again, err := searcher.Search(t.Context(), second)
			if err != nil || inner.calls != 2 || len(again.Results) != 10 ||
				again.Results[0].Title != "call2-result10" {
				t.Fatalf(
					"changed continuation calls=%d rows=%d error=%v",
					inner.calls,
					len(again.Results),
					err,
				)
			}
		})
	}
}

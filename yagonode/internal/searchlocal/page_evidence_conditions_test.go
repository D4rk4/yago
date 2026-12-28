package searchlocal

import (
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
)

func TestPageEvidenceKeepsVerifiedTextWhenThePageLostThePhrase(t *testing.T) {
	const verified = "the amber lantern remains visible"
	for _, test := range []struct{ name, current, want string }{
		{"phrase remains", "a new amber lantern text", "a new amber lantern text"},
		{"phrase is absent", "the amber light and the lantern remain visible", verified},
	} {
		t.Run(test.name, func(t *testing.T) {
			page := documentstore.Document{
				NormalizedURL: "https://example.test/guide", ExtractedText: test.current,
			}
			index := conditionConfusableIndex(t, "disk", unionDocuments(page))
			searcher := NewPageEvidenceSearcher(pageEvidenceInner{response: searchcore.Response{
				Results: []searchcore.Result{{
					DocumentID: page.NormalizedURL, URL: page.NormalizedURL,
					Source: searchcore.SourceLocal, Snippet: verified,
				}},
			}}, index.(searchindex.SearchEvidenceSource))
			response, err := searcher.Search(t.Context(), searchcore.RequestWithParsedQuery(
				searchcore.Request{Query: `"amber lantern"`, Limit: 10, Offset: 10},
			))
			if err != nil || len(response.Results) != 1 ||
				response.Results[0].Snippet != test.want {
				t.Fatalf("response = %#v, error = %v", response, err)
			}
		})
	}
}

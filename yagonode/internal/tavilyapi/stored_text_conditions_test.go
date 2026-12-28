package tavilyapi

import (
	"reflect"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func TestSearchUsesStoredTextOnlyWhenItSatisfiesTheQueryConditions(t *testing.T) {
	const (
		url      = "https://example.test/guide"
		verified = "the amber lantern remains visible"
		apart    = "the amber light and the lantern remain visible"
	)
	for _, test := range []struct {
		name   string
		query  string
		source searchcore.Source
		stored documentstore.Document
		want   string
	}{
		{
			"phrase in the text", `"amber lantern"`, searchcore.SourceLocal,
			documentstore.Document{ExtractedText: "a new amber lantern text"},
			"a new amber lantern text",
		},
		{
			"phrase in a heading", `"amber lantern"`, searchcore.SourceLocal,
			documentstore.Document{ExtractedText: apart, Headings: []string{"Amber lantern"}},
			apart,
		},
		{
			"phrase in an inbound link", `"amber lantern"`, searchcore.SourceLocal,
			documentstore.Document{
				ExtractedText: apart, Inlinks: []documentstore.AnchorText{{Text: "amber lantern"}},
			},
			apart,
		},
		{
			"no condition", "amber lantern", searchcore.SourceLocal,
			documentstore.Document{ExtractedText: apart},
			apart,
		},
		{
			"phrase absent from the changed page", `"amber lantern"`, searchcore.SourceLocal,
			documentstore.Document{ExtractedText: apart},
			verified,
		},
		{
			"phrase absent from the page of a peer row", `"amber lantern"`, searchcore.SourceRemote,
			documentstore.Document{ExtractedText: apart},
			verified,
		},
		{
			"excluded phrase in the changed page", `lantern -"amber light"`, searchcore.SourceLocal,
			documentstore.Document{ExtractedText: apart},
			verified,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			endpoint, _, documents := richSearchEndpoint()
			test.stored.Title = "Stored guide"
			test.stored.ContentType = "text/html"
			test.stored.Images = []documentstore.ImageMetadata{
				{URL: "https://example.test/new.png"},
			}
			documents.rows[url] = test.stored
			result, images, included, err := endpoint.responseResult(
				t.Context(),
				SearchRequest{Query: test.query, IncludeRawContent: "text", IncludeImages: true},
				searchcore.RequestWithParsedQuery(searchcore.Request{Query: test.query}),
				searchcore.Result{
					URL: url, Title: "Verified guide", Snippet: verified, Source: test.source,
				},
			)
			if err != nil || !included || result.Content != test.want {
				t.Fatalf("row = %#v, included = %t, error = %v", result, included, err)
			}
			stored := test.want != verified
			if stored != (result.RawContent != nil) || stored != (result.Title == "Stored guide") ||
				stored != (len(images) == 1) ||
				stored == reflect.DeepEqual(result.Images, []string{}) {
				t.Fatalf("row = %#v, images = %v, want stored text = %t", result, images, stored)
			}
		})
	}
}

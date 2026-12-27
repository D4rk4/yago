package searchremote

import (
	"testing"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func TestRemotePayloadKeepsFirstTitle(t *testing.T) {
	for _, test := range []struct {
		first  string
		second string
		want   string
	}{
		{"", "second", "second"},
		{"first", "second", "first"},
		{"first", "", "first"},
		{"", "", ""},
	} {
		result := mergedRemoteResultPayload(
			searchcore.Result{Title: test.first}, searchcore.Result{Title: test.second},
		)
		if result.Title != test.want {
			t.Errorf(
				"titles %q and %q = %q, want %q",
				test.first,
				test.second,
				result.Title,
				test.want,
			)
		}
	}
}

func TestPeerFusionPreservesAuthorExclusions(t *testing.T) {
	for _, test := range []struct {
		name       string
		first      string
		second     string
		wantAuthor string
		wantRows   int
	}{
		{"excluded author second", "", "Ada Finch", "Ada Finch", 0},
		{"excluded author first", "Ada Finch", "", "Ada Finch", 0},
		{"different author second", "", "Bea Reed", "Bea Reed", 1},
		{"different author first", "Bea Reed", "", "Bea Reed", 1},
		{"unknown authors", "", "", "", 1},
		{"excluded author wins conflict", "Ada Finch", "Bea Reed", "Ada Finch", 0},
		{"different author wins conflict", "Bea Reed", "Ada Finch", "Bea Reed", 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			identity := hashFor("fused-author")
			rows := []yagomodel.URIMetadataRow{
				metadataRow(t, identity, "https://example.test/guide", "amber lantern"),
				metadataRow(t, identity, "https://example.test/guide", "amber lantern"),
			}
			for index, author := range []string{test.first, test.second} {
				if author != "" {
					rows[index].Properties[yagomodel.URLMetaAuthor] = yagomodel.EncodeBase64WireForm(
						author,
					)
				}
			}
			request := searchcore.Request{Query: "amber", Terms: []string{"amber"}, Limit: 10}
			remote := searcher{weights: weightsOrDefault(nil)}
			fused := remote.response(t.Context(), request, []peerSearchResult{
				{peer: yagomodel.Seed{Hash: "000000000001"}, response: searchResponse(rows[0])},
				{peer: yagomodel.Seed{Hash: "zzzzzzzzzzz1"}, response: searchResponse(rows[1])},
			}, nil)
			if len(fused.Results) != 1 {
				t.Fatalf("fused rows = %d, want 1", len(fused.Results))
			}
			if fused.Results[0].Author != test.wantAuthor {
				t.Errorf("fused author = %q, want %q", fused.Results[0].Author, test.wantAuthor)
			}
			request = searchcore.RequestWithParsedQuery(searchcore.Request{
				Query: "amber -author:Ada", Source: searchcore.SourceGlobal, Limit: 10,
			})
			response, err := searchcore.NewFederatedSearcher(
				&remoteEvidenceSessionSource{},
				&remoteEvidenceSessionSource{results: fused.Results},
			).Search(t.Context(), request)
			if err != nil || len(response.Results) != test.wantRows ||
				len(response.PartialFailures) != 0 {
				t.Fatalf(
					"filtered rows = %d, failures = %#v, error = %v",
					len(response.Results),
					response.PartialFailures,
					err,
				)
			}
		})
	}
}

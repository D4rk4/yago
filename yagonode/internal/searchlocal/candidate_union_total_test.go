package searchlocal

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
)

type unionAnswer struct {
	total      int
	lowerBound bool
	hosts      []string
}

type unexaminedCandidateIndex struct{ candidateIndex }

func (unexaminedCandidateIndex) SearchEvidence(
	_ context.Context,
	_ searchindex.SearchRequest,
	results []searchindex.SearchResult,
) ([]searchindex.SearchResult, error) {
	return results, nil
}

func TestUnionAnswerCountsOnlyProvenRows(t *testing.T) {
	strict := unionDocument("strict", "amber lantern cobalt", "amber lantern cobalt")
	proven := unionDocument("proven", "amber lantern", "amber lantern")
	refused := unionDocument("refused", "amber", "lantern")
	for _, test := range []struct {
		name      string
		documents conditionConfusableDocuments
		want      unionAnswer
	}{
		{"strict row", unionDocuments(strict), unionAnswer{total: 1, hosts: []string{"strict.example.test"}}},
		{"proven relaxed row", unionDocuments(proven), unionAnswer{total: 1, hosts: []string{"proven.example.test"}}},
		{"refused relaxed row", unionDocuments(refused), unionAnswer{}},
		{"all kinds", unionDocuments(strict, proven, refused), unionAnswer{total: 2, hosts: []string{"proven.example.test", "strict.example.test"}}},
		{"rows below the examined depth", repeatedUnionDocuments(60, "amber lantern"), unionAnswer{total: 30, lowerBound: true}},
		{"matches outside the window", repeatedUnionDocuments(120, "amber lantern"), unionAnswer{total: 30, lowerBound: true}},
		{"full strict window", repeatedUnionDocuments(101, "amber lantern cobalt"), unionAnswer{total: 101, hosts: []string{"page.example.test"}}},
	} {
		for _, backend := range []string{"memory", "disk"} {
			t.Run(test.name+"/"+backend, func(t *testing.T) {
				index := conditionConfusableIndex(t, backend, test.documents)
				plain := requireUnionAnswer(t, index, false, unionAnswer{
					total: test.want.total, lowerBound: test.want.lowerBound,
				})
				faceted := requireUnionAnswer(t, index, true, test.want)
				if !slices.Equal(plain, faceted) {
					t.Fatalf("rows without facets = %q, with facets = %q", plain, faceted)
				}
			})
		}
	}
}

func TestUnionAnswerWithoutAProofOfEachRelaxedRowIsALowerBound(t *testing.T) {
	strict := searchindex.SearchResultSet{
		Results: []searchindex.SearchResult{
			{DocumentID: "strict", URL: "https://strict.example.test/"},
		},
		Total:  1,
		Facets: []searchindex.FacetGroup{{Name: "host"}},
	}
	relaxed := searchindex.SearchResultSet{
		Results: []searchindex.SearchResult{
			{DocumentID: "relaxed", URL: "https://relaxed.example.test/"},
		},
		Total: 1,
	}
	failure := errors.New("relaxed search unavailable")
	bounded := relaxed
	bounded.TotalLowerBound = true
	for _, test := range []struct {
		name  string
		index searchindex.SearchIndex
		rows  int
		err   error
	}{
		{"unexamined row", &unexaminedCandidateIndex{candidateIndex{strict: strict, relaxed: relaxed}}, 1, nil},
		{"failed relaxed search", &candidateIndex{strict: strict, relaxErr: failure}, 1, failure},
		{"bounded relaxed search", &candidateIndex{strict: strict, relaxed: bounded}, 2, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			set, err := (localSearcher{index: test.index}).searchCandidates(
				t.Context(),
				searchindex.SearchRequest{
					Terms: []string{"amber", "lantern", "cobalt"}, MaxResults: 10, WithFacets: true,
				},
			)
			if !errors.Is(err, test.err) || len(set.Results) != test.rows ||
				set.Total != test.rows || !set.TotalLowerBound || len(set.Facets) != 0 {
				t.Fatalf("set = %#v, error = %v", set, err)
			}
		})
	}
}

func unionDocument(host, title, text string) documentstore.Document {
	return documentstore.Document{
		NormalizedURL: "https://" + host + ".example.test/", Title: title,
		ExtractedText: text, Language: "en",
	}
}

func unionDocuments(documents ...documentstore.Document) conditionConfusableDocuments {
	stored := make(conditionConfusableDocuments, len(documents))
	for _, document := range documents {
		stored[document.NormalizedURL] = document
	}

	return stored
}

func repeatedUnionDocuments(count int, text string) conditionConfusableDocuments {
	documents := make([]documentstore.Document, count)
	for position := range documents {
		documents[position] = unionDocument("page", text, text)
		documents[position].NormalizedURL += fmt.Sprintf("%03d", position)
	}

	return unionDocuments(documents...)
}

func requireUnionAnswer(
	t *testing.T, index searchindex.SearchIndex, facets bool, want unionAnswer,
) []string {
	t.Helper()
	response, err := NewSearcher(index).Search(t.Context(), searchcore.RequestWithParsedQuery(
		searchcore.Request{
			Query: "amber lantern cobalt", Source: searchcore.SourceLocal,
			Limit: 100, Language: "en", WithFacets: facets,
		},
	))
	if err != nil || len(response.PartialFailures) != 0 {
		t.Fatalf("failures = %v, error = %v", response.PartialFailures, err)
	}
	var hosts []string
	for _, group := range response.Facets {
		if group.Name != "host" {
			continue
		}
		for _, term := range group.Terms {
			hosts = append(hosts, term.Term)
		}
	}
	slices.Sort(hosts)
	if response.TotalResults != want.total ||
		response.Availability.TotalLowerBound != want.lowerBound ||
		!slices.Equal(hosts, want.hosts) || want.hosts == nil && len(response.Facets) != 0 {
		t.Fatalf("total = %d, lower bound = %t, facets = %v, want %+v",
			response.TotalResults, response.Availability.TotalLowerBound, response.Facets, want)
	}
	addresses := make([]string, len(response.Results))
	for position, result := range response.Results {
		addresses[position] = result.URL
	}

	return addresses
}

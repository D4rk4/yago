package searchindex

import (
	"slices"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func TestDottedCandidateRequestPreservesOtherWords(t *testing.T) {
	for _, tc := range []struct {
		name  string
		terms []string
		want  []string
	}{
		{"replace split words", []string{"guide", "node", "js", "guide"}, []string{"guide", "node.js", "guide"}},
		{"append absent literal", []string{"guide", "other"}, []string{"guide", "other", "node.js"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := SearchRequest{
				Terms: tc.terms, JoinedAlternatives: []string{"node.js"},
				RequiredLiterals: []string{"node.js"}, ExpansionTerms: []string{"guidebook"},
			}
			got := dottedCandidateRequest(request, "node.js")
			if !slices.Equal(got.Terms, tc.want) || got.Query != strings.Join(tc.want, " ") ||
				len(
					got.JoinedAlternatives,
				) != 0 || len(got.RequiredLiterals) != 0 || len(got.ExpansionTerms) != 0 {
				t.Fatalf("alternative = %+v", got)
			}
			if len(request.JoinedAlternatives) != 1 || len(request.RequiredLiterals) != 1 {
				t.Fatal("original request was changed")
			}
		})
	}
}

func TestUniqueQueryWordsPreservesOrder(t *testing.T) {
	got := uniqueQueryWords([]string{"amber", "lantern", "amber"})
	if !slices.Equal(got, []string{"amber", "lantern"}) {
		t.Fatalf("unique words = %q", got)
	}
}

func TestStoredTextConditionsIncludeAnchorText(t *testing.T) {
	doc := documentstore.Document{Inlinks: []documentstore.AnchorText{{Text: "amber lantern"}}}
	if !documentSatisfiesTextConditions(
		doc,
		SearchRequest{RequiredPhrases: []string{"amber lantern"}},
	) ||
		documentSatisfiesTextConditions(
			doc,
			SearchRequest{RequiredPhrases: []string{"lantern amber"}},
		) {
		t.Fatal("anchor phrase matching did not preserve order")
	}
}

func TestBleveCandidatesPreserveJoinedAndPhraseConditions(t *testing.T) {
	index, err := NewBleveMemoryIndex(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, doc := range []documentstore.Document{
		{NormalizedURL: "https://example.test/one", Title: "node.js amber lantern"},
		{NormalizedURL: "https://example.test/two", Title: "node js amber distant lantern"},
	} {
		if err := index.Index(t.Context(), doc); err != nil {
			t.Fatal(err)
		}
	}
	for _, request := range []SearchRequest{
		{Query: "node js", Terms: []string{"node", "js"}, JoinedAlternatives: []string{"node.js", "c#"}, MaxResults: 10},
		{Query: "amber lantern", Terms: []string{"amber", "lantern"}, RequiredPhrases: []string{"amber lantern"}, Relaxed: true, MaxResults: 10},
		{Query: "node amber lantern", Terms: []string{"node", "amber", "lantern"}, RequiredPhrases: []string{"amber lantern"}, Relaxed: true, MaxResults: 10},
	} {
		result, err := index.Search(t.Context(), request)
		if err != nil || len(result.Results) == 0 {
			t.Fatalf("request=%+v rows=%d error=%v", request, len(result.Results), err)
		}
		if len(request.RequiredPhrases) > 0 &&
			(len(result.Results) != 1 || result.Results[0].URL != "https://example.test/one") {
			t.Fatalf("phrase results = %+v", result.Results)
		}
	}
}

package searchindex

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func TestStoredTextConditions(t *testing.T) {
	doc := documentstore.Document{
		Title: "Amber lantern", Headings: []string{"New new York", "Ёлка дом"},
		ExtractedText: "The slow fox. A/B testing. C#-style. Machine distant learning. 1 2 3.",
	}
	cases := []struct {
		name string
		req  SearchRequest
		want bool
	}{
		{"phrase title", SearchRequest{RequiredPhrases: []string{"AMBER lantern"}}, true},
		{"phrase heading", SearchRequest{RequiredPhrases: []string{"new new york"}}, true},
		{
			"phrase repeated refused",
			SearchRequest{RequiredPhrases: []string{"new york new"}},
			false,
		},
		{"phrase field boundary", SearchRequest{RequiredPhrases: []string{"lantern new"}}, false},
		{
			"phrase inflection refused",
			SearchRequest{RequiredPhrases: []string{"slow foxes"}},
			false,
		},
		{"distinct yo", SearchRequest{RequiredPhrases: []string{"елка дом"}}, false},
		{"same yo", SearchRequest{RequiredPhrases: []string{"ёлка дом"}}, true},
		{
			"excluded phrase present",
			SearchRequest{ExcludedPhrases: []string{"amber lantern"}},
			false,
		},
		{
			"excluded phrase apart",
			SearchRequest{ExcludedPhrases: []string{"machine learning"}},
			true,
		},
		{"literal internal dash", SearchRequest{RequiredLiterals: []string{"c#"}}, true},
		{"literal punctuation", SearchRequest{RequiredLiterals: []string{"a/b"}}, true},
		{"literal absent", SearchRequest{RequiredLiterals: []string{"a&b"}}, false},
		{"short present", SearchRequest{RequiredShortTerms: []string{"a"}}, true},
		{"short absent", SearchRequest{RequiredShortTerms: []string{"z"}}, false},
		{"adjacent punctuation", SearchRequest{RequiredAdjacent: []string{"a/b"}}, true},
		{"adjacent spaced", SearchRequest{RequiredAdjacent: []string{"machine/learning"}}, false},
		{"excluded joined present", SearchRequest{ExcludedLiterals: []string{"a/b"}}, false},
		{"excluded joined absent", SearchRequest{ExcludedLiterals: []string{"a&c"}}, true},
		{"excluded symbol distinct", SearchRequest{ExcludedLiterals: []string{"c++"}}, true},
		{
			"excluded exact version distinct",
			SearchRequest{ExcludedLiterals: []string{"1.2.3"}},
			true,
		},
		{
			"excluded symbol case insensitive",
			SearchRequest{ExcludedLiterals: []string{"C#"}},
			false,
		},
		{
			"excluded joined case insensitive",
			SearchRequest{ExcludedLiterals: []string{"AMBER-LANTERN"}},
			false,
		},
		{
			"excluded joined spaced",
			SearchRequest{ExcludedLiterals: []string{"amber-lantern"}},
			false,
		},
		{
			"excluded joined nonadjacent",
			SearchRequest{ExcludedLiterals: []string{"machine-learning"}},
			true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := documentSatisfiesTextConditions(doc, tc.req); got != tc.want {
				t.Fatalf("matched = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestJoinedAlternativesDoNotRequireStoredText(t *testing.T) {
	if hasRequiredTextConditions(SearchRequest{JoinedAlternatives: []string{"node.js"}}) {
		t.Fatal("joined alternatives do not require a stored text check")
	}
	if !hasRequiredTextConditions(SearchRequest{RequiredPhrases: []string{"amber lantern"}}) {
		t.Fatal("a required phrase needs a stored text check")
	}
}

func TestExcludedMetadataConditions(t *testing.T) {
	doc := documentstore.Document{
		NormalizedURL: "https://docs.example.test/forum/report.pdf",
		Language:      "ru",
		ContentType:   "application/pdf",
		Metadata:      map[string]string{"author": "Jane Writer"},
	}
	cases := []struct {
		name string
		req  SearchRequest
		want bool
	}{
		{"url match", SearchRequest{ExcludedInURL: []string{"FORUM"}}, false},
		{"url absent", SearchRequest{ExcludedInURL: []string{"archive"}}, true},
		{"tld match", SearchRequest{ExcludedTLD: []string{".TEST"}}, false},
		{"tld trailing dot", SearchRequest{ExcludedTLD: []string{"test."}}, false},
		{"tld absent", SearchRequest{ExcludedTLD: []string{"invalid"}}, true},
		{"type match", SearchRequest{ExcludedFileTypes: []string{"pdf"}}, false},
		{"type absent", SearchRequest{ExcludedFileTypes: []string{"html"}}, true},
		{"language match", SearchRequest{ExcludedLanguages: []string{"RU"}}, false},
		{"language absent", SearchRequest{ExcludedLanguages: []string{"en"}}, true},
		{"author match", SearchRequest{ExcludedAuthors: []string{"WRITER"}}, false},
		{"author absent", SearchRequest{ExcludedAuthors: []string{"editor"}}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := allowsDocument(doc, tc.req); got != tc.want {
				t.Fatalf("matched = %v, want %v", got, tc.want)
			}
		})
	}
	doc.Language = ""
	if !allowsDocument(doc, SearchRequest{ExcludedLanguages: []string{"ru"}}) {
		t.Fatal("unknown language was excluded")
	}
}

func TestDiskTextConditionBudgetReturnsConfirmedRows(t *testing.T) {
	var docs []documentstore.Document
	for index := 0; index < 5; index++ {
		docs = append(docs, documentstore.Document{
			NormalizedURL: fmt.Sprintf("https://example.test/%d", index),
			Title:         "amber lantern", ExtractedText: "amber lantern",
		})
	}
	directory := newFakeDocumentDirectory(docs...)
	index, err := NewBleveDiskIndex(
		t.Context(),
		filepath.Join(t.TempDir(), "search.bleve"),
		directory,
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	for _, doc := range docs {
		if err := index.Index(t.Context(), doc); err != nil {
			t.Fatal(err)
		}
	}
	req := SearchRequest{
		Query:           "amber lantern",
		Terms:           []string{"amber", "lantern"},
		RequiredPhrases: []string{"amber lantern"},
		MaxResults:      4,
	}
	partial, _, err := index.searchTextConditionHitsWithin(t.Context(), req, len(docs), 2)
	if err != nil {
		t.Fatal(err)
	}
	if !partial.Partial || len(partial.Results) != 2 || partial.Total != 2 {
		t.Fatalf("partial = %#v", partial)
	}
	complete, _, err := index.searchTextConditionHitsWithin(t.Context(), req, len(docs), 10)
	if err != nil {
		t.Fatal(err)
	}
	if complete.Partial || complete.TotalLowerBound || len(complete.Results) != 4 ||
		complete.Total != 5 {
		t.Fatalf("complete = %#v", complete)
	}
}

func TestDiskStopPhraseBudgetKeepsConfirmedRows(t *testing.T) {
	docs := []documentstore.Document{
		{NormalizedURL: "https://example.test/one", Title: "to be", ExtractedText: "to be"},
		{NormalizedURL: "https://example.test/two", Title: "to be", ExtractedText: "to be"},
		{NormalizedURL: "https://example.test/three", Title: "not here", ExtractedText: "not here"},
		{
			NormalizedURL: "https://example.test/four",
			Title:         "not there",
			ExtractedText: "not there",
		},
	}
	index, err := NewBleveDiskIndex(
		t.Context(),
		filepath.Join(t.TempDir(), "search.bleve"),
		newFakeDocumentDirectory(docs...),
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	if err := index.IndexBatch(t.Context(), docs); err != nil {
		t.Fatal(err)
	}
	req := SearchRequest{
		Query:           "to be",
		Terms:           []string{"to", "be"},
		RequiredPhrases: []string{"to be"},
		MaxResults:      4,
	}
	partial, _, err := index.searchTextConditionHitsWithin(t.Context(), req, len(docs), 2)
	if err != nil || !partial.Partial || !partial.TotalLowerBound || len(partial.Results) == 0 ||
		partial.Total != len(partial.Results) {
		t.Fatalf(
			"partial rows=%d total=%d lower=%t partial=%t error=%v",
			len(partial.Results),
			partial.Total,
			partial.TotalLowerBound,
			partial.Partial,
			err,
		)
	}
	complete, _, err := index.searchTextConditionHitsWithin(t.Context(), req, len(docs), 10)
	if err != nil || complete.Partial || complete.TotalLowerBound || len(complete.Results) != 2 ||
		complete.Total != 2 {
		t.Fatalf(
			"complete rows=%d total=%d lower=%t partial=%t error=%v",
			len(complete.Results),
			complete.Total,
			complete.TotalLowerBound,
			complete.Partial,
			err,
		)
	}
}

func TestDiskTextConditionStopsAfterConfirmedLookahead(t *testing.T) {
	var docs []documentstore.Document
	for position := 0; position < 300; position++ {
		docs = append(docs, documentstore.Document{
			NormalizedURL: fmt.Sprintf("https://example.test/%03d", position),
			Title:         "amber lantern", ExtractedText: "amber lantern",
		})
	}
	directory := newFakeDocumentDirectory(docs...)
	index, err := NewBleveDiskIndex(
		t.Context(),
		filepath.Join(t.TempDir(), "search.bleve"),
		directory,
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	if err := index.IndexBatch(t.Context(), docs); err != nil {
		t.Fatal(err)
	}
	req := SearchRequest{
		Query:           "amber lantern",
		Terms:           []string{"amber", "lantern"},
		RequiredPhrases: []string{"amber lantern"},
		MaxResults:      10,
	}
	directory.loads = 0
	result, err := index.Search(t.Context(), req)
	if err != nil || result.Partial || !result.TotalLowerBound || len(result.Results) != 10 ||
		result.Total != 10 ||
		directory.loads != 10 {
		t.Fatalf("result=%#v loads=%d error=%v", result, directory.loads, err)
	}
	req.MaxResults = len(docs)
	result, err = index.Search(t.Context(), req)
	if err != nil || result.Partial || result.TotalLowerBound || len(result.Results) != len(docs) ||
		result.Total != len(docs) {
		t.Fatalf("full ranked result=%#v error=%v", result, err)
	}
	req.MaxResults = 10
	req.WithFacets = true
	directory.loads = 0
	result, err = index.Search(t.Context(), req)
	if err != nil || result.Partial || result.Total != len(docs) ||
		len(result.Results) != req.MaxResults ||
		directory.loads != len(docs)+completeDiskSearchPageHits {
		t.Fatalf("faceted result=%#v loads=%d error=%v", result, directory.loads, err)
	}
}

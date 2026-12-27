package searchcore

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestQueryReviewLiteralShapes(t *testing.T) {
	cases := []struct {
		query    string
		literal  []string
		adjacent []string
	}{
		{"C# tutorial", []string{"c#"}, nil},
		{"C++", []string{"c++"}, nil},
		{".NET", []string{".net"}, nil},
		{"1.2.3", []string{"1.2.3"}, nil},
		{"HTTP/2 nginx", nil, []string{"http/2"}},
		{"USB-C hub", nil, []string{"usb-c"}},
		{"A/B testing", nil, []string{"a/b"}},
		{"AT&T", nil, []string{"at&t"}},
		{"R&D", nil, []string{"r&d"}},
		{"real-time chat", nil, nil},
		{"state-of-the-art", nil, nil},
		{"санкт-петербург", nil, nil},
		{"github.com", nil, nil},
		{"node.js", nil, nil},
		{"covid-19", nil, nil},
	}
	for _, tc := range cases {
		t.Run(tc.query, func(t *testing.T) {
			parsed := ParseTextQuery(tc.query)
			if !slices.Equal(parsed.RequiredLiterals, tc.literal) ||
				!slices.Equal(parsed.RequiredAdjacent, tc.adjacent) {
				t.Fatalf(
					"literals = %q, adjacent = %q",
					parsed.RequiredLiterals,
					parsed.RequiredAdjacent,
				)
			}
		})
	}
}

func TestQueryReviewNegativeConditionsStayWhole(t *testing.T) {
	for _, value := range []string{"C++", "C#", "node.js", "real-time"} {
		parsed := ParseTextQuery("widget -" + value)
		if len(parsed.ExcludedTerms) != 0 ||
			!slices.Equal(parsed.ExcludedLiterals, []string{value}) {
			t.Errorf(
				"negative %q: terms = %q, literals = %q",
				value,
				parsed.ExcludedTerms,
				parsed.ExcludedLiterals,
			)
		}
	}
	for _, value := range []string{"client/server model", "read-only memory"} {
		parsed := ParseTextQuery(`widget -"` + value + `"`)
		if len(parsed.ExcludedTerms) != 0 || !slices.Equal(parsed.ExcludePhrases, []string{value}) {
			t.Errorf(
				"negative phrase %q: terms = %q, phrases = %q",
				value,
				parsed.ExcludedTerms,
				parsed.ExcludePhrases,
			)
		}
	}
}

func TestQueryReviewUnclosedQuotesAreOrdinary(t *testing.T) {
	for _, tc := range []struct {
		query    string
		terms    []string
		excluded []string
	}{
		{`"amber lantern`, []string{"amber", "lantern"}, nil},
		{`-"amber lantern`, nil, []string{"amber", "lantern"}},
		{`'90s music`, []string{"90s", "music"}, nil},
		{`5" pipe "steel`, []string{"5", "pipe", "steel"}, nil},
	} {
		parsed := ParseTextQuery(tc.query)
		if len(parsed.RequiredPhrases) != 0 || len(parsed.ExcludePhrases) != 0 ||
			!slices.Equal(
				parsed.Terms,
				tc.terms,
			) || !slices.Equal(parsed.ExcludedTerms, tc.excluded) {
			t.Errorf("%q: parsed = %#v", tc.query, parsed)
		}
	}
}

func TestQueryReviewRequestParsingIsIdempotentAndDoesNotMutateInput(t *testing.T) {
	input := Request{
		Query:             `widget -inurl:forum -tld:test -filetype:pdf -language:ru -author:smith`,
		ExcludedInURL:     append(make([]string, 0, 4), "existing-url"),
		ExcludedTLD:       append(make([]string, 0, 4), "existing-tld"),
		ExcludedFileTypes: append(make([]string, 0, 4), "existing-type"),
		ExcludedLanguages: append(make([]string, 0, 4), "existing-language"),
		ExcludedAuthors:   append(make([]string, 0, 4), "existing-author"),
	}
	first := RequestWithParsedQuery(input)
	second := RequestWithParsedQuery(first)
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("repeated parsing differs: first = %#v, second = %#v", first, second)
	}
	for _, group := range [][]string{input.ExcludedInURL, input.ExcludedTLD, input.ExcludedFileTypes, input.ExcludedLanguages, input.ExcludedAuthors} {
		if len(group) != 1 || group[:cap(group)][1] != "" {
			t.Fatalf("input slice changed: %q", group[:cap(group)])
		}
	}
}

func TestQueryReviewExistingConditionsDoNotAlias(t *testing.T) {
	input := Request{
		Query:             "widget",
		ExcludeDomains:    []string{"existing.example"},
		ExcludedInURL:     []string{"existing-url"},
		ExcludedTLD:       []string{"existing-tld"},
		ExcludedFileTypes: []string{"existing-type"},
		ExcludedLanguages: []string{"existing-language"},
		ExcludedAuthors:   []string{"existing-author"},
	}
	parsed := RequestWithParsedQuery(input)
	for _, group := range [][]string{parsed.ExcludeDomains, parsed.ExcludedInURL, parsed.ExcludedTLD, parsed.ExcludedFileTypes, parsed.ExcludedLanguages, parsed.ExcludedAuthors} {
		group[0] = "changed"
	}
	for _, group := range [][]string{input.ExcludeDomains, input.ExcludedInURL, input.ExcludedTLD, input.ExcludedFileTypes, input.ExcludedLanguages, input.ExcludedAuthors} {
		if group[0] == "changed" {
			t.Fatal("parsing shared a caller slice")
		}
	}
}

func TestQueryReviewApostrophesDoNotCloseInsideWords(t *testing.T) {
	for _, query := range []string{`'tis what it isn't`, `'90s rock 'n' roll`} {
		parsed := ParseTextQuery(query)
		for _, phrase := range parsed.RequiredPhrases {
			if strings.Contains(phrase, " ") {
				t.Errorf("query %q produced mandatory phrase %q", query, phrase)
			}
		}
	}
	parsed := ParseTextQuery(`"amber lantern" tail`)
	if !slices.Equal(parsed.RequiredPhrases, []string{"amber lantern"}) {
		t.Fatalf("closed phrase = %q", parsed.RequiredPhrases)
	}
}

func TestQueryReviewNegativeModifiers(t *testing.T) {
	parsed, err := ParsePublicRequest(
		Request{
			Query: "widget -inurl:forum -tld:test -filetype:pdf -language:ru -/language/FR -author:smith -near -/date -site:.example.test -site:https://other.test/a",
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(parsed.ExcludedInURL, []string{"forum"}) ||
		!slices.Equal(parsed.ExcludedTLD, []string{"test"}) ||
		!slices.Equal(parsed.ExcludedFileTypes, []string{"pdf"}) ||
		!slices.Equal(parsed.ExcludedLanguages, []string{"ru", "fr"}) ||
		!slices.Equal(parsed.ExcludedAuthors, []string{"smith"}) ||
		!slices.Equal(parsed.ExcludedTerms, []string{"near"}) ||
		!slices.Equal(parsed.ExcludeDomains, []string{"example.test", "other.test"}) {
		t.Fatalf("parsed = %#v", parsed)
	}
}

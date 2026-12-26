package searchcore

import (
	"slices"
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
			if !slices.Equal(parsed.RequiredLiterals, tc.literal) || !slices.Equal(parsed.RequiredAdjacent, tc.adjacent) {
				t.Fatalf("literals = %q, adjacent = %q", parsed.RequiredLiterals, parsed.RequiredAdjacent)
			}
		})
	}
}

func TestQueryReviewNegativeConditionsStayWhole(t *testing.T) {
	for _, value := range []string{"C++", "C#", "node.js", "real-time"} {
		parsed := ParseTextQuery("widget -" + value)
		if len(parsed.ExcludedTerms) != 0 || !slices.Equal(parsed.ExcludedLiterals, []string{value}) {
			t.Errorf("negative %q: terms = %q, literals = %q", value, parsed.ExcludedTerms, parsed.ExcludedLiterals)
		}
	}
	for _, value := range []string{"client/server model", "read-only memory"} {
		parsed := ParseTextQuery(`widget -"` + value + `"`)
		if len(parsed.ExcludedTerms) != 0 || !slices.Equal(parsed.ExcludePhrases, []string{value}) {
			t.Errorf("negative phrase %q: terms = %q, phrases = %q", value, parsed.ExcludedTerms, parsed.ExcludePhrases)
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
			!slices.Equal(parsed.Terms, tc.terms) || !slices.Equal(parsed.ExcludedTerms, tc.excluded) {
			t.Errorf("%q: parsed = %#v", tc.query, parsed)
		}
	}
}

func TestQueryReviewNegativeModifiers(t *testing.T) {
	parsed, err := ParsePublicRequest(Request{Query: "widget -inurl:forum -tld:test -filetype:pdf -language:ru -author:smith -near -/date -site:.example.test -site:https://other.test/a"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(parsed.ExcludedInURL, []string{"forum"}) ||
		!slices.Equal(parsed.ExcludedTLD, []string{"test"}) ||
		!slices.Equal(parsed.ExcludedFileTypes, []string{"pdf"}) ||
		!slices.Equal(parsed.ExcludedLanguages, []string{"ru"}) ||
		!slices.Equal(parsed.ExcludedAuthors, []string{"smith"}) ||
		!slices.Equal(parsed.ExcludedTerms, []string{"near"}) ||
		!slices.Equal(parsed.ExcludeDomains, []string{"example.test", "other.test"}) {
		t.Fatalf("parsed = %#v", parsed)
	}
}

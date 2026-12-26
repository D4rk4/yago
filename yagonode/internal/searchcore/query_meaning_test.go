package searchcore

import (
	"slices"
	"testing"
)

func TestPublicQueryKeepsSignificantTerms(t *testing.T) {
	cases := []struct {
		query string
		terms []string
	}{
		{"Raspberry Pi 4", []string{"raspberry", "pi", "4"}},
		{"Raspberry Pi 5", []string{"raspberry", "pi", "5"}},
		{"витамин Д", []string{"витамин", "д"}},
		{"витамин С", []string{"витамин", "с"}},
		{"C# tutorial", []string{"c", "tutorial"}},
		{"C tutorial", []string{"c", "tutorial"}},
		{"R stats", []string{"r", "stats"}},
		{"HTTP/2 nginx", []string{"http", "2", "nginx"}},
		{"USB-C hub", []string{"usb", "c", "hub"}},
		{"C", []string{"c"}},
		{"R", []string{"r"}},
		{"Д", []string{"д"}},
		{"ordinary search", []string{"ordinary", "search"}},
	}
	for _, tc := range cases {
		t.Run(tc.query, func(t *testing.T) {
			got, err := ParsePublicRequest(Request{Query: tc.query})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got.Terms, tc.terms) {
				t.Fatalf("terms = %q, want %q", got.Terms, tc.terms)
			}
		})
	}
}

func TestPublicQueryKeepsLiteralTokens(t *testing.T) {
	cases := []struct {
		query   string
		literal string
	}{
		{"C# tutorial", "c#"}, {"C++", "c++"}, {".NET", ".net"},
		{"F#", "f#"}, {"node.js", "node.js"}, {"1.2.3", "1.2.3"},
		{"HTTP/2 nginx", "http/2"}, {"USB-C hub", "usb-c"},
		{"A/B testing", "a/b"}, {"AT&T", "at&t"}, {"R&D", "r&d"},
	}
	for _, tc := range cases {
		t.Run(tc.query, func(t *testing.T) {
			got, err := ParsePublicTextQuery(tc.query)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got.RequiredLiterals, []string{tc.literal}) {
				t.Fatalf("literals = %q, want %q", got.RequiredLiterals, tc.literal)
			}
		})
	}
	got, err := ParsePublicTextQuery("ordinary search")
	if err != nil || len(got.RequiredLiterals) != 0 {
		t.Fatalf("ordinary literals = %q, error = %v", got.RequiredLiterals, err)
	}
}

func TestPublicQueryKeepsQuotedConditions(t *testing.T) {
	got, err := ParsePublicRequest(Request{Query: `widget "amber lantern" -"blue mirror"`})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.RequiredPhrases, []string{"amber lantern"}) ||
		!slices.Equal(got.ExcludedPhrases, []string{"blue mirror"}) {
		t.Fatalf("phrase conditions = %q / %q", got.RequiredPhrases, got.ExcludedPhrases)
	}
}

func TestPublicQueryMergesExcludedSites(t *testing.T) {
	got, err := ParsePublicRequest(Request{
		Query:          "widget site:example.test -site:docs.example.test -site:other.test",
		ExcludeDomains: []string{"existing.test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.SiteHost != "example.test" {
		t.Errorf("site = %q, want example.test", got.SiteHost)
	}
	if want := []string{"existing.test", "docs.example.test", "other.test"}; !slices.Equal(got.ExcludeDomains, want) {
		t.Errorf("excluded domains = %q, want %q", got.ExcludeDomains, want)
	}
	if !slices.Equal(got.Terms, []string{"widget"}) {
		t.Errorf("terms = %q, want widget", got.Terms)
	}
}

func TestPublicQueryKeepsExcludedPhraseTogether(t *testing.T) {
	got, err := ParsePublicTextQuery(`widget -"amber lantern" -obsolete`)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"amber lantern"}; !slices.Equal(got.ExcludePhrases, want) {
		t.Errorf("excluded phrases = %q, want %q", got.ExcludePhrases, want)
	}
	if want := []string{"obsolete"}; !slices.Equal(got.ExcludedTerms, want) {
		t.Errorf("excluded terms = %q, want %q", got.ExcludedTerms, want)
	}
}

func TestPublicQueryRejectsUnsupportedNegativeModifiers(t *testing.T) {
	for _, modifier := range []string{
		"-inurl:guide", "-tld:test", "-filetype:pdf", "-language:en", "-/language/en",
		"-author:smith", "-/date", "-near",
	} {
		t.Run(modifier, func(t *testing.T) {
			if _, err := ParsePublicRequest(Request{Query: "widget " + modifier}); err == nil {
				t.Fatalf("negative modifier %q was accepted", modifier)
			}
		})
	}
}

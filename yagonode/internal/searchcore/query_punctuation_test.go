package searchcore

import (
	"slices"
	"testing"
)

func TestNormalizeTextQuerySeparatesCompoundDashes(t *testing.T) {
	raw := `гном-гномыч "state-of-the-art" -legacy-system site:foo-bar.example author:Doe-Smith`
	want := `гном гномыч "state of the art" -legacy-system site:foo-bar.example author:Doe-Smith`
	if got := NormalizeTextQuery(raw); got != want {
		t.Fatalf("normalized query = %q, want %q", got, want)
	}
}

func TestNormalizeTextQueryKeepsOnlyNegativeJoinedTokens(t *testing.T) {
	for _, test := range []struct {
		query string
		want  string
	}{
		{"amber -real-time", "amber -real-time"},
		{"amber real-time", "amber real time"},
		{`amber -"real-time"`, `amber -"real time"`},
	} {
		if got := NormalizeTextQuery(test.query); got != test.want {
			t.Errorf("normalized query = %q, want %q", got, test.want)
		}
	}
}

func TestParseTextQuerySeparatesUnicodeDashes(t *testing.T) {
	parsed := ParseTextQuery(`гном-гномыч альфа—бета -legacy–system`)
	if want := []string{"гном", "гномыч", "альфа", "бета"}; !slices.Equal(parsed.Terms, want) {
		t.Fatalf("terms = %q, want %q", parsed.Terms, want)
	}
	if want := []string{"legacy", "system"}; !slices.Equal(parsed.ExcludedTerms, want) {
		t.Fatalf("excluded terms = %q, want %q", parsed.ExcludedTerms, want)
	}
}

func TestParseTextQueryDoesNotPromoteCompoundWordsToOperators(t *testing.T) {
	parsed := ParseTextQuery(`near-death experience -near-failure`)
	if parsed.Near {
		t.Fatal("compound near word became a query operator")
	}
	if want := []string{"near", "death", "experience"}; !slices.Equal(parsed.Terms, want) {
		t.Fatalf("terms = %q, want %q", parsed.Terms, want)
	}
	if len(parsed.ExcludedTerms) != 0 ||
		!slices.Equal(parsed.ExcludedLiterals, []string{"near-failure"}) {
		t.Fatalf(
			"excluded terms = %q, literals = %q",
			parsed.ExcludedTerms,
			parsed.ExcludedLiterals,
		)
	}
}

func TestNormalizeTextQueryKeepsCompoundNegationAcrossApostrophe(t *testing.T) {
	if got, want := NormalizeTextQuery(`-don't-stop`), `-don't-stop`; got != want {
		t.Fatalf("normalized query = %q, want %q", got, want)
	}
}

package searchcore

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/querymatch"
)

func TestTypographicQuotesLeaveWordsOrdinary(t *testing.T) {
	parsed := ParseTextQuery("“amber lantern”")
	words := querymatch.SurfaceWords(strings.Join(parsed.Terms, " "))
	if !slices.Equal(words, []string{"amber", "lantern"}) ||
		len(parsed.RequiredPhrases) != 0 || len(parsed.ExcludePhrases) != 0 {
		t.Fatalf(
			"terms = %q, required = %q, excluded = %q",
			parsed.Terms,
			parsed.RequiredPhrases,
			parsed.ExcludePhrases,
		)
	}
	if straight := ParseTextQuery(
		`"amber lantern"`,
	); reflect.DeepEqual(
		parsed.RequiredPhrases,
		straight.RequiredPhrases,
	) {
		t.Fatalf(
			"typographic quotes created the straight-quote condition: %q",
			parsed.RequiredPhrases,
		)
	}
}

package searchcore

import (
	"reflect"
	"testing"
)

func TestTypographicQuotesLeaveWordsOrdinary(t *testing.T) {
	parsed := ParseTextQuery("“amber lantern”")
	if len(parsed.Terms) != 2 || len(parsed.RequiredPhrases) != 0 || len(parsed.ExcludePhrases) != 0 {
		t.Fatalf("terms = %q, required = %q, excluded = %q", parsed.Terms, parsed.RequiredPhrases, parsed.ExcludePhrases)
	}
	if straight := ParseTextQuery(`"amber lantern"`); reflect.DeepEqual(parsed.RequiredPhrases, straight.RequiredPhrases) {
		t.Fatalf("typographic quotes created the straight-quote condition: %q", parsed.RequiredPhrases)
	}
}

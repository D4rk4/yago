package searchcore

import (
	"slices"
	"testing"
)

func TestQuotedQueryConditionsDistinguishSingleWords(t *testing.T) {
	for _, test := range []struct {
		name     string
		query    string
		terms    []string
		required []string
		excluded []string
	}{
		{"single quoted word is ordinary", "rock 'n' roll", []string{"rock", "n", "roll"}, nil, nil},
		{"single quoted phrase is required", "rock 'amber lantern'", []string{"rock", "amber", "lantern"}, []string{"amber lantern"}, nil},
		{"single quoted joined words are required", "rock 'amber-lantern'", []string{"rock", "amber", "lantern"}, []string{"amber-lantern"}, nil},
		{"double quoted word is required", `rock "amber"`, []string{"rock", "amber"}, []string{"amber"}, nil},
		{"negative single quoted word is excluded", "rock -'amber'", []string{"rock"}, nil, []string{"amber"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			parsed := ParseTextQuery(test.query)
			if !slices.Equal(parsed.Terms, test.terms) ||
				!slices.Equal(parsed.RequiredPhrases, test.required) ||
				!slices.Equal(parsed.ExcludePhrases, test.excluded) {
				t.Fatalf(
					"terms = %q, required = %q, excluded = %q",
					parsed.Terms,
					parsed.RequiredPhrases,
					parsed.ExcludePhrases,
				)
			}
		})
	}
}

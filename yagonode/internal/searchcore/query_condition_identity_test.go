package searchcore

import (
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/querymatch"
)

func TestQueryConditionIdentitySeparatesConditionGroupsAndValues(t *testing.T) {
	identity := QueryConditionIdentity
	phrase := Request{Query: "amber lantern", RequiredPhrases: []string{"amber lantern"}}
	equivalent := Request{Query: "amber lantern", RequiredPhrases: []string{"amber lantern"}}
	if identity(phrase) != identity(equivalent) {
		t.Fatal("identical conditions have different identities")
	}
	for _, other := range []Request{
		{Query: "amber lantern"},
		{Query: "amber lantern", ExcludedPhrases: []string{"amber lantern"}},
		{Query: "amber lantern", RequiredPhrases: []string{"amber", "lantern"}},
		{Query: "amber lantern", RequiredPhrases: []string{"amber lanter"}},
	} {
		if identity(phrase) == identity(other) {
			t.Fatalf("conditions share an identity: %+v", other)
		}
	}
	if identity(Request{RequiredPhrases: []string{"a", "bc"}}) ==
		identity(Request{RequiredPhrases: []string{"ab", "c"}}) {
		t.Fatal("different value boundaries share an identity")
	}
}

func TestQuotedQueryConditionRequiresMatchingQuotes(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  bool
	}{
		{`"amber lantern"`, true},
		{"'amber lantern'", true},
		{`"`, false},
		{"'", false},
		{`"amber lantern'`, false},
		{"'amber lantern\"", false},
		{"amber lantern", false},
	} {
		if got := quotedQueryCondition(tc.value); got != tc.want {
			t.Errorf("quotedQueryCondition(%q) = %t, want %t", tc.value, got, tc.want)
		}
	}
}

func TestLiteralShapesRejectIncompleteAndNonWordTokens(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  bool
	}{
		{".net", true},
		{".9", false},
		{"c#", true},
		{"-#", false},
		{"#", false},
		{"2.4", true},
		{"2..4", false},
		{"2.a", false},
		{"2", false},
	} {
		if got := querymatch.ExactLiteralShape(tc.value); got != tc.want {
			t.Errorf("exactLiteralShape(%q) = %t, want %t", tc.value, got, tc.want)
		}
	}
	for _, tc := range []struct {
		value string
		want  bool
	}{
		{"a/b", true}, {"alpha/beta", false}, {"a/!", false}, {"!/a", false}, {"a/b/c", false},
	} {
		if got := adjacentLiteralShape(tc.value); got != tc.want {
			t.Errorf("adjacentLiteralShape(%q) = %t, want %t", tc.value, got, tc.want)
		}
	}
}

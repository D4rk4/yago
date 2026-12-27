package hostrank

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
)

func TestCompactAuthorityTableOwnsSortedEntries(t *testing.T) {
	domains := []string{"a.example", "b.example", "z.test"}
	evidence := []AuthorityEvidence{{Score: 0.1, Confidence: 0.2}, {}, {Score: 0.8, Confidence: 1}}
	table, err := NewSortedAuthorityTable(domains, evidence)
	if err != nil {
		t.Fatal(err)
	}
	domains[0] = "changed.example"
	evidence[0].Score = 1
	if table.Len() != 3 || table.Rank("a.example") != 0.1 || table.Confidence("a.example") != 0.2 {
		t.Fatalf("table lost owned evidence: %#v", table)
	}
	if got, found := table.Lookup("b.example"); !found || got != (AuthorityEvidence{}) {
		t.Fatalf("known zero evidence = %#v, %t", got, found)
	}
	for _, domain := range []string{"", "0.example", "c.example", "zz.test"} {
		if got, found := table.Lookup(domain); found || got != (AuthorityEvidence{}) {
			t.Fatalf("unknown domain %q = %#v, %t", domain, got, found)
		}
	}
	var ordered []AuthorityEntry
	table.Each(func(domain string, value AuthorityEvidence) {
		ordered = append(ordered, AuthorityEntry{Domain: domain, Evidence: value})
	})
	want := []AuthorityEntry{
		{Domain: "a.example", Evidence: AuthorityEvidence{Score: 0.1, Confidence: 0.2}},
		{Domain: "b.example"},
		{Domain: "z.test", Evidence: AuthorityEvidence{Score: 0.8, Confidence: 1}},
	}
	if !reflect.DeepEqual(ordered, want) {
		t.Fatalf("ordered entries = %#v, want %#v", ordered, want)
	}
}

func TestCompactAuthorityTableRejectsInvalidSortedInput(t *testing.T) {
	for _, testCase := range []struct {
		domains  []string
		evidence []AuthorityEvidence
	}{
		{[]string{"b", "a"}, make([]AuthorityEvidence, 2)},
		{[]string{"a", "a"}, make([]AuthorityEvidence, 2)},
		{[]string{"a"}, nil},
	} {
		if table, err := NewSortedAuthorityTable(
			testCase.domains,
			testCase.evidence,
		); err == nil ||
			table != nil {
			t.Fatalf("invalid sorted input was accepted: %#v", testCase)
		}
	}
	if table, err := NewSortedAuthorityTable(
		[]string{},
		[]AuthorityEvidence{},
	); err != nil || table == nil ||
		table.Len() != 0 {
		t.Fatalf("empty table = %#v, %v", table, err)
	}
}

func TestAuthorityNameSizeBound(t *testing.T) {
	name := strings.Repeat("a", 1<<20)
	entry := func(index int) AuthorityEntry {
		return AuthorityEntry{Domain: name[:index]}
	}
	if bytes, err := authorityNameBytes(92_682, entry); err != nil || bytes != 4_294_930_221 {
		t.Fatalf("names below the limit = %d, %v", bytes, err)
	}
	if _, err := authorityNameBytes(92_683, entry); err == nil {
		t.Fatal("oversized names were accepted")
	}
	lastName := strings.Repeat("b", 37_074)
	maximum := func(index int) AuthorityEntry {
		if index == 92_682 {
			return AuthorityEntry{Domain: lastName}
		}
		return entry(index)
	}
	if bytes, err := authorityNameBytes(92_683, maximum); err != nil || bytes != math.MaxUint32 {
		t.Fatalf("names at the limit = %d, %v", bytes, err)
	}
}

func TestCompactAuthorityTableRefusesInvalidJSONEvidence(t *testing.T) {
	table, err := NewAuthorityTable([]AuthorityEntry{{
		Domain: "a.test", Evidence: AuthorityEvidence{Score: math.NaN()},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := table.MarshalJSON(); err == nil {
		t.Fatal("invalid JSON evidence was accepted")
	}
}

func TestCompactAuthorityTableUnsortedEntriesAndLegacyJSON(t *testing.T) {
	entries := []AuthorityEntry{
		{Domain: "z.test", Evidence: AuthorityEvidence{Score: 0.8, Confidence: 1}},
		{Domain: "a.test", Evidence: AuthorityEvidence{Score: 0.3, Confidence: 0.4}},
	}
	table, err := NewAuthorityTable(entries)
	if err != nil {
		t.Fatal(err)
	}
	entries[1].Evidence = AuthorityEvidence{}
	if table.Rank("a.test") != 0.3 {
		t.Fatal("table retained the input map")
	}
	encoded, err := json.Marshal(table)
	if err != nil ||
		string(
			encoded,
		) != `{"a.test":{"Score":0.3,"Confidence":0.4},"z.test":{"Score":0.8,"Confidence":1}}` {
		t.Fatalf("legacy JSON = %s, %v", encoded, err)
	}
	decoded, err := DecodeAuthorityTableJSON(encoded)
	if err != nil || !reflect.DeepEqual(decoded, table) {
		t.Fatalf("legacy JSON decode = %#v, %v", decoded, err)
	}
	if _, err := DecodeAuthorityTableJSON([]byte(`{"broken":`)); err == nil {
		t.Fatal("malformed authority JSON was accepted")
	}
	decoded, err = DecodeAuthorityTableJSON([]byte(`null`))
	if err != nil || decoded != nil {
		t.Fatalf("null authority = %#v, %v", decoded, err)
	}
}

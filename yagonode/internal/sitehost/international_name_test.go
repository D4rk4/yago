package sitehost

import (
	"slices"
	"testing"
)

func TestBothSpellingsOfAnInternationalNameAreOneSite(t *testing.T) {
	const unicode, ascii = "bücher.example", "xn--bcher-kva.example"
	for _, pair := range [][2]string{
		{unicode, ascii},
		{ascii, unicode},
		{unicode, unicode},
		{ascii, ascii},
		{"www." + unicode, ascii},
		{ascii, "www." + unicode},
		{"BÜCHER.example.", ascii},
		{"XN--BCHER-KVA.example", unicode},
	} {
		if !Matches(pair[0], pair[1]) {
			t.Errorf("Matches(%q, %q) = false", pair[0], pair[1])
		}
	}
	for _, pair := range [][2]string{
		{"bucher.example", ascii},
		{"docs." + unicode, ascii},
		{"evil" + unicode, ascii},
		{unicode + ".evil", ascii},
	} {
		if Matches(pair[0], pair[1]) {
			t.Errorf("Matches(%q, %q) = true", pair[0], pair[1])
		}
	}
	if got := Equivalents(unicode); !slices.Equal(got, []string{ascii, "www." + ascii}) {
		t.Fatalf("Equivalents(%q) = %v", unicode, got)
	}
}

func TestUnderAcceptsAnUnderscoreBesideAnInternationalLabel(t *testing.T) {
	for _, constraint := range []string{"bücher.example", "xn--bcher-kva.example", " .bücher.example. "} {
		for _, host := range []string{"a_b.bücher.example", "a_b.xn--bcher-kva.example"} {
			if !Under(host, constraint) {
				t.Errorf("Under(%q, %q) = false", host, constraint)
			}
		}
		if Under("evilbücher.example", constraint) {
			t.Errorf("Under accepted a label suffix for %q", constraint)
		}
	}
}

func TestDomainNameKeepsNamesWithoutAnInternationalForm(t *testing.T) {
	for _, check := range []struct{ name, want string }{
		{" A_B.Example. ", "a_b.example"},
		{"-edge-.example", "-edge-.example"},
		{"[2001:DB8::1]", "[2001:db8::1]"},
		{"2001:DB8:0:0:0:0:0:1", "2001:db8::1"},
		{"2001:db8::1", "2001:db8::1"},
		{"2001:db8::1::2", "2001:db8::1::2"},
		{"\u200dü.example", "\u200dü.example"},
		{"", ""},
	} {
		if got := DomainName(check.name); got != check.want {
			t.Errorf("DomainName(%q) = %q, want %q", check.name, got, check.want)
		}
	}
}

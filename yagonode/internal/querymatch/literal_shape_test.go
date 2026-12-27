package querymatch

import "testing"

func TestExcludedLiteralUsesItsShape(t *testing.T) {
	for _, test := range []struct {
		literal string
		text    string
		want    bool
	}{
		{"1.2.3", "version 1.2.3", true},
		{"1.2.3", "version 1 2 3", false},
		{"10.5", "version 10.5", true},
		{"10.5", "version 10 5", false},
		{"C#", "C# tutorial", true},
		{"C#", "C## tutorial", false},
		{".NET", ".NET runtime", true},
		{".NET", "NET runtime", false},
		{"real-time", "real time guide", true},
		{"real-time", "real distant time", false},
		{"node.js", "node js guide", true},
		{"node.js", "node distant js", false},
		{"amber", "amber's guide", true},
		{"amber", "ambergris guide", false},
		{"amber", "amber guide", true},
		{"", "text", false},
	} {
		if got := AnyFieldMatchesExcludedLiteral(
			[]string{test.text},
			test.literal,
		); got != test.want {
			t.Errorf("literal %q in %q = %t, want %t", test.literal, test.text, got, test.want)
		}
	}
}

func TestExactLiteralShape(t *testing.T) {
	for _, test := range []struct {
		value string
		want  bool
	}{
		{".net", true},
		{".", false},
		{"", false},
		{".9", false},
		{".n9", false},
		{"c#", true},
		{"c++", true},
		{"-#", false},
		{"#", false},
		{"2.4", true},
		{"2..4", false},
		{"2.a", false},
		{"2", false},
	} {
		if got := ExactLiteralShape(test.value); got != test.want {
			t.Errorf("shape %q = %t, want %t", test.value, got, test.want)
		}
	}
}

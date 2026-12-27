package querymatch

import (
	"slices"
	"testing"
)

func TestSurfaceWordsNormalizeAndKeepInternalApostrophes(t *testing.T) {
	got := SurfaceWords("  Ａmber, can't ’tis d’Art ＢＯＸ! ")
	want := []string{"amber", "can't", "tis", "d’art", "box"}
	if !slices.Equal(got, want) {
		t.Fatalf("words = %q, want %q", got, want)
	}
	if got := SurfaceWords("..."); len(got) != 0 {
		t.Fatalf("punctuation words = %q", got)
	}
}

func TestSurfaceTokensCanStopBeforeTheLastWord(t *testing.T) {
	text := "amber lantern"
	var words []string
	for start, end := range SurfaceTokens(text) {
		words = append(words, text[start:end])
		break
	}
	if !slices.Equal(words, []string{"amber"}) {
		t.Fatalf("words = %q", words)
	}
}

func TestAnyFieldMatchesPhrase(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fields []string
		phrase string
		want   bool
	}{
		{"normalized", []string{"other", "ＡＭＢＥＲ lantern"}, "amber lantern", true},
		{"single word", []string{"amber"}, "amber", true},
		{"different single word", []string{"lantern"}, "amber", false},
		{"repeated words", []string{"new new lantern"}, "new lantern", true},
		{"wrong order", []string{"lantern amber"}, "amber lantern", false},
		{"separate fields", []string{"amber", "lantern"}, "amber lantern", false},
		{"empty phrase", []string{"amber"}, "...", false},
		{"empty field", []string{"...", "amber lantern"}, "amber lantern", true},
		{"no field words", []string{"..."}, "amber lantern", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := AnyFieldMatchesPhrase(tc.fields, tc.phrase); got != tc.want {
				t.Fatalf("matched = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestAnyFieldMatchesBareWord(t *testing.T) {
	for _, tc := range []struct {
		fields []string
		word   string
		want   bool
	}{
		{[]string{"C# and C++", "Ａ lantern"}, "a", true},
		{[]string{"C# and C++"}, "c", false},
		{[]string{"C# and C"}, "c", true},
		{[]string{"lanterns"}, "lantern", false},
	} {
		if got := AnyFieldMatchesBareWord(tc.fields, tc.word); got != tc.want {
			t.Errorf("fields %q word %q = %t, want %t", tc.fields, tc.word, got, tc.want)
		}
	}
}

func TestAnyFieldMatchesLiteralBoundaries(t *testing.T) {
	for _, tc := range []struct {
		fields  []string
		literal string
		want    bool
	}{
		{[]string{"prefixc# c#suffix", "Ａ c#."}, "C#", true},
		{[]string{"prefixc#", "c#suffix"}, "c#", false},
		{[]string{"x c#suffix c#"}, "c#", true},
		{[]string{"c#"}, "", false},
		{[]string{"c#"}, "c++", false},
		{[]string{"λc#", "c#λ"}, "c#", false},
		{[]string{"C##"}, "C#", false},
		{[]string{"C#+"}, "C#", false},
		{[]string{"C+++"}, "C++", false},
		{[]string{"C++#"}, "C++", false},
		{[]string{"C#, C#/C++"}, "C#", true},
		{[]string{"C#/C++"}, "C++", true},
	} {
		if got := AnyFieldMatchesLiteral(tc.fields, tc.literal); got != tc.want {
			t.Errorf("fields %q literal %q = %t, want %t", tc.fields, tc.literal, got, tc.want)
		}
	}
}

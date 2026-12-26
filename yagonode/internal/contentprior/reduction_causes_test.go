package contentprior

import (
	"reflect"
	"testing"
)

func TestReductionCauses(t *testing.T) {
	for _, tc := range []struct {
		name     string
		evidence Evidence
		want     []string
	}{
		{"unknown", Evidence{}, nil},
		{"clean", Evidence{Known: true, FunctionWordFraction: 0.2, AlphabeticFraction: 1}, nil},
		{"function words", Evidence{Known: true, FunctionWordFraction: 0.1, AlphabeticFraction: 1}, []string{"function-words"}},
		{"symbols", Evidence{Known: true, FunctionWordFraction: 0.2, SymbolFraction: 0.1, AlphabeticFraction: 1}, []string{"symbols"}},
		{"alphabetic", Evidence{Known: true, FunctionWordFraction: 0.2, AlphabeticFraction: 0.5}, []string{"alphabetic"}},
		{"repetition", Evidence{Known: true, FunctionWordFraction: 0.2, AlphabeticFraction: 1, RepetitionFraction: 0.4}, []string{"repetition"}},
		{"overlap", Evidence{Known: true, FunctionWordFraction: 0.1, SymbolFraction: 0.05, AlphabeticFraction: 0.5, RepetitionFraction: 0.4}, []string{"function-words", "symbols", "alphabetic", "repetition"}},
		{"zero function score", Evidence{Known: true, SymbolFraction: 0.1, AlphabeticFraction: 1, RepetitionFraction: 0.4}, []string{"function-words"}},
		{"full repetition hides function and symbol effects", Evidence{Known: true, FunctionWordFraction: 0.1, SymbolFraction: 0.05, AlphabeticFraction: 1, RepetitionFraction: 1}, []string{"repetition"}},
		{"no symbol score retains alphabetic effect", Evidence{Known: true, FunctionWordFraction: 0.1, SymbolFraction: 0.1, AlphabeticFraction: 0.5}, []string{"function-words", "symbols", "alphabetic"}},
		{"zero alphabetic and symbol scores", Evidence{Known: true, FunctionWordFraction: 0.1, SymbolFraction: 0.1, RepetitionFraction: 0.4}, []string{"symbols", "alphabetic"}},
		{"zero alphabetic score with remaining symbol score", Evidence{Known: true, FunctionWordFraction: 0.1, SymbolFraction: 0.05, RepetitionFraction: 0.4}, []string{"function-words", "symbols", "alphabetic", "repetition"}},
		{"zero symbol score with remaining alphabetic score", Evidence{Known: true, FunctionWordFraction: 0.1, SymbolFraction: 0.1, AlphabeticFraction: 0.5, RepetitionFraction: 0.4}, []string{"function-words", "symbols", "alphabetic", "repetition"}},
		{"ideal alphabetic threshold", Evidence{Known: true, FunctionWordFraction: 0.2, AlphabeticFraction: idealAlphabeticFraction}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ReductionCauses(tc.evidence); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("causes = %v, want %v", got, tc.want)
			}
		})
	}
}

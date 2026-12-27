package querymatch

import (
	"strings"
	"unicode"
)

func ExactLiteralShape(value string) bool {
	if len(value) > 1 && value[0] == '.' && allLetters(value[1:]) {
		return true
	}
	base := strings.TrimRight(value, "#+")
	if base != "" && base != value && WordRunesOnly(base) {
		return true
	}
	return dottedNumberLiteral(value)
}

func dottedNumberLiteral(value string) bool {
	parts := strings.Split(value, ".")
	if len(parts) < 2 {
		return false
	}
	for _, part := range parts {
		if part == "" {
			return false
		}
		for _, character := range part {
			if !unicode.IsDigit(character) {
				return false
			}
		}
	}

	return true
}

func allLetters(value string) bool {
	for _, character := range value {
		if !unicode.IsLetter(character) {
			return false
		}
	}

	return true
}

func WordRunesOnly(value string) bool {
	for _, character := range value {
		if !unicode.IsLetter(character) && !unicode.IsNumber(character) &&
			!unicode.IsMark(character) {
			return false
		}
	}

	return true
}

func AnyFieldMatchesExcludedLiteral(fields []string, literal string) bool {
	if ExactLiteralShape(literal) || len(SurfaceWords(literal)) <= 1 {
		return AnyFieldMatchesLiteral(fields, literal)
	}
	return AnyFieldMatchesPhrase(fields, literal)
}

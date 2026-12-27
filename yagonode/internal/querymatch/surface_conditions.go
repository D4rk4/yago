package querymatch

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

func SurfaceWords(text string) []string {
	text = strings.ToLower(norm.NFKC.String(text))
	var words []string
	for start, end := range SurfaceTokens(text) {
		words = append(words, text[start:end])
	}

	return words
}

func SurfaceTokens(text string) func(func(int, int) bool) {
	return func(yield func(int, int) bool) {
		start := -1
		for index, character := range text {
			wordCharacter := surfaceWordRune(character) ||
				surfaceApostrophe(text, index, character, start)
			if wordCharacter {
				if start < 0 {
					start = index
				}
				continue
			}
			if start >= 0 && !yield(start, index) {
				return
			}
			start = -1
		}
		if start >= 0 {
			yield(start, len(text))
		}
	}
}

func surfaceApostrophe(text string, index int, character rune, start int) bool {
	if start < 0 || (character != '\'' && character != '’' && character != '＇') {
		return false
	}
	_, width := utf8.DecodeRuneInString(text[index:])
	next, _ := utf8.DecodeRuneInString(text[index+width:])

	return surfaceWordRune(next)
}

func surfaceWordRune(character rune) bool {
	return unicode.IsLetter(character) || unicode.IsNumber(character) || unicode.IsMark(character)
}

func AnyFieldMatchesPhrase(fields []string, phrase string) bool {
	sought := SurfaceWords(phrase)
	if len(sought) == 0 {
		return false
	}
	for _, field := range fields {
		words := SurfaceWords(field)
		if len(words) == 0 {
			continue
		}
		for start := 0; start+len(sought) <= len(words); start++ {
			matched := true
			for index, word := range sought {
				if words[start+index] != word {
					matched = false
					break
				}
			}
			if matched {
				return true
			}
		}
	}

	return false
}

func AnyFieldMatchesBareWord(fields []string, word string) bool {
	word = strings.ToLower(norm.NFKC.String(word))
	for _, field := range fields {
		field = strings.ToLower(norm.NFKC.String(field))
		for start, end := range SurfaceTokens(field) {
			if field[start:end] == word &&
				(end == len(field) || !strings.ContainsRune("#+", rune(field[end]))) {
				return true
			}
		}
	}

	return false
}

func AnyFieldMatchesLiteral(fields []string, literal string) bool {
	literal = strings.ToLower(norm.NFKC.String(literal))
	if literal == "" {
		return false
	}
	for _, field := range fields {
		field = strings.ToLower(norm.NFKC.String(field))
		for offset := 0; offset < len(field); {
			found := strings.Index(field[offset:], literal)
			if found < 0 {
				break
			}
			start := offset + found
			end := start + len(literal)
			if literalBoundaries(field, literal, start, end) {
				return true
			}
			offset = start + 1
		}
	}

	return false
}

func literalBoundaries(field, literal string, start, end int) bool {
	return surfaceBoundary(field[:start], true) && surfaceBoundary(field[end:], false) &&
		!continuedLiteralSymbol(literal, field[end:])
}

func continuedLiteralSymbol(literal, following string) bool {
	return len(following) > 0 && strings.ContainsRune("#+", rune(literal[len(literal)-1])) &&
		strings.ContainsRune("#+", rune(following[0]))
}

func surfaceBoundary(text string, previous bool) bool {
	if text == "" {
		return true
	}
	var character rune
	if previous {
		character, _ = utf8.DecodeLastRuneInString(text)
	} else {
		character, _ = utf8.DecodeRuneInString(text)
	}

	return !surfaceWordRune(character)
}

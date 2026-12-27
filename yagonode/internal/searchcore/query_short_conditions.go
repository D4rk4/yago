package searchcore

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/D4rk4/yago/yagonode/internal/stopwords"
)

func RequiredShortConditions(query string, terms, literals []string) []string {
	var short []string
	tokens := PositiveQueryTokens(query)
	positive := strings.Join(tokens, " ")
	hasLowercase := strings.IndexFunc(positive, unicode.IsLower) >= 0
	words := queryShapeWords(positive)
	position := 0
	for _, token := range tokens {
		tokenWords := queryShapeWords(token)
		literal := slices.ContainsFunc(literals, func(value string) bool {
			return strings.EqualFold(value, strings.TrimPrefix(token, "+"))
		})
		joined := len(tokenWords) > 1 && strings.Contains(token, ".")
		for _, word := range tokenWords {
			character, width := utf8.DecodeRuneInString(word)
			term := strings.ToLower(word)
			if width != 0 && width == len(word) && slices.Contains(terms, term) && !literal &&
				!joined {
				if len(terms) == 1 || position == 0 && hasLowercase &&
					unicode.IsUpper(character) && !stopwords.IsStopword(term) {
					short = append(short, term)
				} else if position > 0 && (unicode.IsDigit(character) || position == len(words)-1 ||
					hasLowercase && unicode.IsUpper(character)) {
					short = append(short, term)
				}
			}
			position++
		}
	}

	return short
}

func queryShapeWords(query string) []string {
	return strings.FieldsFunc(query, func(value rune) bool {
		return !unicode.IsLetter(value) && !unicode.IsNumber(value) && !unicode.IsMark(value)
	})
}

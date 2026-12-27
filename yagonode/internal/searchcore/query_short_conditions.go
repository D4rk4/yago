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
	words := foldedTokens(positive)
	position := 0
	for _, token := range tokens {
		tokenWords := foldedTokens(token)
		literal := slices.ContainsFunc(literals, func(value string) bool {
			return strings.EqualFold(value, strings.TrimPrefix(token, "+"))
		})
		joined := len(tokenWords) > 1 && strings.Contains(token, ".")
		for _, word := range tokenWords {
			term := strings.ToLower(word)
			if !literal && !joined && slices.Contains(terms, term) &&
				requiredShortWord(word, position, len(words), len(terms), hasLowercase) {
				short = append(short, term)
			}
			position++
		}
	}

	return short
}

func requiredShortWord(word string, position, words, terms int, hasLowercase bool) bool {
	character, width := utf8.DecodeRuneInString(word)
	if width == 0 || width != len(word) {
		return false
	}
	if terms == 1 {
		return true
	}
	if position == 0 {
		return hasLowercase && unicode.IsUpper(character) &&
			!stopwords.IsStopword(strings.ToLower(word))
	}
	return requiredLaterShortWord(character, position, words, hasLowercase)
}

func requiredLaterShortWord(character rune, position, words int, hasLowercase bool) bool {
	return unicode.IsDigit(character) || position == words-1 ||
		hasLowercase && unicode.IsUpper(character)
}

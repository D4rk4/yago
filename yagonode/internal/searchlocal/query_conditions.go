package searchlocal

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func candidateTerms(terms []string, short, adjacent, literals []string) []string {
	if len(terms) <= 1 {
		return append([]string(nil), terms...)
	}
	kept := make([]string, 0, len(terms))
	for _, term := range terms {
		if utf8.RuneCountInString(term) != 1 || slices.Contains(short, term) ||
			slices.ContainsFunc(literals, func(literal string) bool {
				return slices.Contains(strings.Split(literal, "."), term)
			}) || slices.ContainsFunc(adjacent, func(pair string) bool {
			return slices.Contains(strings.Fields(pair), term)
		}) {
			kept = append(kept, term)
		}
	}
	if len(kept) == 0 {
		return append([]string(nil), terms...)
	}

	return kept
}

func dottedAlternatives(query string) []string {
	var alternatives []string
	tokens := strings.Fields(query)
	for _, token := range tokens {
		if strings.HasPrefix(token, "-") || !strings.Contains(token, ".") {
			continue
		}
		parsed := searchcore.ParseTextQuery(token)
		if len(parsed.RequiredLiterals) == 0 && len(parsed.Terms) > 1 {
			alternatives = append(alternatives, strings.TrimPrefix(token, "+"))
		}
	}

	return alternatives
}

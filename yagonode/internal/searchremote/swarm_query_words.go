package searchremote

import (
	"strings"
	"unicode/utf8"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/stopwords"
)

type swarmQueryWords struct {
	terms     []string
	positions []int
}

func selectSwarmQueryWords(terms []string) swarmQueryWords {
	var words swarmQueryWords
	longer := hasLongerSwarmWord(terms)
	position := 0
	for _, term := range terms {
		term = strings.TrimSpace(term)
		if term == "" {
			continue
		}
		if !stopwords.IsStopword(term) && (!longer || utf8.RuneCountInString(term) > 1) {
			words.terms = append(words.terms, term)
			words.positions = append(words.positions, position)
		}
		position++
	}
	return completeSwarmQueryWords(terms, words, position, longer)
}

func completeSwarmQueryWords(
	terms []string,
	words swarmQueryWords,
	position int,
	longer bool,
) swarmQueryWords {
	if len(words.terms) == 0 && longer {
		words = selectLongerSwarmWords(terms)
	}
	if len(words.terms) == 0 || len(words.terms) == position {
		return swarmQueryWords{terms: terms}
	}
	return words
}

func hasLongerSwarmWord(terms []string) bool {
	for _, term := range terms {
		if utf8.RuneCountInString(strings.TrimSpace(term)) > 1 {
			return true
		}
	}
	return false
}

func selectLongerSwarmWords(terms []string) swarmQueryWords {
	var words swarmQueryWords
	position := 0
	for _, term := range terms {
		term = strings.TrimSpace(term)
		if term == "" {
			continue
		}
		if utf8.RuneCountInString(term) > 1 {
			words.terms = append(words.terms, term)
			words.positions = append(words.positions, position)
		}
		position++
	}

	return words
}

func (words swarmQueryWords) answer(
	request searchcore.Request,
	response searchcore.Response,
) searchcore.Response {
	response.Request = request
	if words.positions == nil {
		return response
	}
	for _, result := range response.Results {
		for index, ordinal := range result.EvidenceRequirementOrdinals {
			result.EvidenceRequirementOrdinals[index] = words.positions[ordinal]
		}
	}

	return response
}

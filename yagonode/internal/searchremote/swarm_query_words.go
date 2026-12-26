package searchremote

import (
	"strings"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/stopwords"
)

type swarmQueryWords struct {
	terms     []string
	positions []int
}

func selectSwarmQueryWords(terms []string) swarmQueryWords {
	var words swarmQueryWords
	position := 0
	for _, term := range terms {
		term = strings.TrimSpace(term)
		if term == "" {
			continue
		}
		if !stopwords.IsStopword(term) {
			words.terms = append(words.terms, term)
			words.positions = append(words.positions, position)
		}
		position++
	}
	if len(words.terms) == 0 || len(words.terms) == position {
		return swarmQueryWords{terms: terms}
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

package contentprior

import "strings"

func repeatedPhraseFraction(words []string) float64 {
	const phraseWords = 5
	normalized := make([]string, len(words))
	characters := 0
	for index, word := range words {
		normalized[index] = normalizedWord(word)
		characters += len([]rune(normalized[index]))
	}
	if characters == 0 {
		return 0
	}
	seen := make(map[string]struct{}, len(words))
	repeated := 0
	for index := 0; index+phraseWords <= len(words); {
		phrase := strings.Join(normalized[index:index+phraseWords], " ")
		if _, duplicate := seen[phrase]; !duplicate {
			seen[phrase] = struct{}{}
			index++
			continue
		}
		for _, word := range normalized[index : index+phraseWords] {
			repeated += len([]rune(word))
		}
		index += phraseWords
	}
	return float64(repeated) / float64(characters)
}

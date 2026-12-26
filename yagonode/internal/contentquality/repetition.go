package contentquality

import "unicode/utf8"

type wordPair struct {
	first  string
	second string
}

const minimumRepeatedRunWords = 8

func dominantRepeatedRun(words []string) bool {
	if len(words) < minimumRepeatedRunWords {
		return false
	}
	period, characters := repeatedWordPeriod(words)
	if period == 0 || period*4 > len(words) {
		return false
	}
	return repeatedRunDominates(words, period, characters)
}

func repeatedWordPeriod(words []string) (int, int) {
	last := make(map[wordPair]int, len(words))
	distances := make(map[int]int)
	period, highest := 0, 0
	characters := utf8.RuneCountInString(words[len(words)-1])
	for index := 0; index+1 < len(words); index++ {
		characters += utf8.RuneCountInString(words[index])
		pair := wordPair{words[index], words[index+1]}
		if previous, found := last[pair]; found {
			distance := index - previous
			distances[distance]++
			if distances[distance] > highest {
				period, highest = distance, distances[distance]
			}
		}
		last[pair] = index
	}
	return period, characters
}

func repeatedRunDominates(words []string, period, characters int) bool {
	matched, matchedCharacters := 0, 0
	for index := period; index < len(words); index++ {
		if words[index] != words[index-period] {
			matched, matchedCharacters = 0, 0
			continue
		}
		if matched == 0 {
			for _, word := range words[index-period : index] {
				matchedCharacters += utf8.RuneCountInString(word)
			}
		}
		matched++
		matchedCharacters += utf8.RuneCountInString(words[index])
		if matched >= period*3 && period+matched >= minimumRepeatedRunWords &&
			float64(matchedCharacters)/float64(characters) > maximumRepeatedShare {
			return true
		}
	}
	return false
}

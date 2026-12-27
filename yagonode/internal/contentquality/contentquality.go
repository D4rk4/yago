// Package contentquality gates crawled text before it is stored and indexed.
// Deterministic rules keep peers reproducible — no model, no scores, every
// rejection names its rule. Line-based rules are deliberately absent: the
// extractor collapses whitespace, so extracted text has no lines. The
// C4 curly-brace and javascript rules are dropped (a web engine
// indexes technical pages), and unsegmented scripts (CJK, Thai) skip repetition
// checks — word statistics mean nothing without word boundaries.
package contentquality

import (
	"strings"
	"unicode"
)

const (
	unsegmentedSkipShare = 0.3
	maximumRepeatedShare = 2.0 / 3.0
	// loremRunWords is how many consecutive placeholder words mark filler rather
	// than a page discussing the placeholder.
	loremRunWords = 8
	// wordTrimCutset strips the punctuation that clings to a word token.
	wordTrimCutset = ".,!?\u2026:;\"'()[]\u00ab\u00bb\u2014-"
)

// loremWords are the classic lorem ipsum tokens; a long unbroken run of them is
// filler, an isolated mention is a page about typography.
var loremWords = map[string]bool{
	"lorem": true, "ipsum": true, "dolor": true, "sit": true, "amet": true,
	"consectetur": true, "adipiscing": true, "elit": true, "sed": true,
	"do": true, "eiusmod": true, "tempor": true, "incididunt": true,
	"ut": true, "labore": true, "et": true, "dolore": true, "magna": true,
	"aliqua": true, "enim": true, "ad": true, "minim": true, "veniam": true,
	"quis": true, "nostrud": true, "exercitation": true, "ullamco": true,
	"laboris": true, "nisi": true, "aliquip": true, "ex": true, "ea": true,
	"commodo": true, "consequat": true, "duis": true, "aute": true,
	"irure": true, "in": true, "reprehenderit": true, "voluptate": true,
	"velit": true, "esse": true, "cillum": true, "eu": true, "fugiat": true,
	"nulla": true, "pariatur": true,
}

// RejectionRule names the first quality rule the text violates, or returns ""
// for text worth indexing.
func RejectionRule(text string) string {
	words := strings.Fields(text)
	normalized := normalizedWords(words)
	if len(normalized) == 0 {
		return "empty"
	}
	if placeholderText(words) {
		return "lorem-ipsum"
	}
	if unsegmentedScript(text) {
		return ""
	}
	if dominantRepeatedRun(normalized) {
		return "repeated-ngram"
	}

	return ""
}

// placeholderText reports whether filler text makes up a meaningful share of the
// page. Matching the phrase anywhere discarded every page that merely discusses
// it — typography guides, CSS documentation, generators, the encyclopedia entry.
func placeholderText(words []string) bool {
	run := 0
	for _, word := range words {
		if loremWords[strings.ToLower(strings.Trim(word, wordTrimCutset))] {
			run++
			if run >= loremRunWords && run*2 >= len(words) {
				return true
			}
		} else {
			run = 0
		}
	}

	return false
}

func normalizedWords(words []string) []string {
	normalized := make([]string, 0, len(words))
	for _, word := range words {
		word = strings.ToLower(strings.TrimFunc(word, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsNumber(r)
		}))
		if word != "" {
			normalized = append(normalized, word)
		}
	}

	return normalized
}

// unsegmentedScript reports whether a meaningful share of the text's letters
// belongs to scripts written without word separators, where space-token
// statistics are meaningless.
func unsegmentedScript(text string) bool {
	letters, unsegmented := 0, 0
	for _, r := range text {
		if !unicode.IsLetter(r) {
			continue
		}
		letters++
		// Hangul is deliberately absent: Korean separates words with spaces, so
		// its token statistics are meaningful and it must face the gate like any
		// other segmented script. Listing it here let every Korean page, keyword
		// spam included, skip every rule.
		if r > unicode.MaxASCII && unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana,
			unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Myanmar) {
			unsegmented++
		}
	}

	return letters > 0 && float64(unsegmented)/float64(letters) > unsegmentedSkipShare
}

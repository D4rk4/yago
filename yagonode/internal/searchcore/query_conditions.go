package searchcore

import (
	"strings"
	"unicode"
)

func (p *ParsedQuery) addNegativeModifier(token, lower string) bool {
	switch {
	case strings.HasPrefix(lower, operatorSite):
		domain := strings.ToLower(strings.TrimSpace(token[len(operatorSite):]))
		if domain != "" {
			appendUniquePhrase(&p.ExcludedDomains, domain)
		}
	case lower == operatorDate, lower == operatorNear,
		strings.HasPrefix(lower, operatorLanguageColon),
		strings.HasPrefix(lower, operatorLanguageSlash),
		strings.HasPrefix(lower, operatorInURL),
		strings.HasPrefix(lower, operatorTLD),
		strings.HasPrefix(lower, operatorFileType),
		strings.HasPrefix(lower, operatorAuthor):
		p.unsupportedModifiers = append(p.unsupportedModifiers, "-"+token)
	default:
		return false
	}

	return true
}

func (p *ParsedQuery) addQueryConditions(token string) {
	negative := strings.HasPrefix(token, "-")
	value := strings.TrimPrefix(strings.TrimPrefix(token, "-"), "+")
	if len(value) > 0 && (value[0] == '"' || value[0] == '\'') {
		quote := value[0]
		phrase := strings.TrimSpace(value[1:])
		if len(phrase) > 0 && phrase[len(phrase)-1] == quote {
			phrase = strings.TrimSpace(phrase[:len(phrase)-1])
		}
		phrase = strings.ToLower(phrase)
		if phrase == "" {
			return
		}
		if negative {
			appendUniquePhrase(&p.ExcludePhrases, phrase)
		} else {
			appendUniquePhrase(&p.RequiredPhrases, phrase)
		}

		return
	}
	if !negative && hasSignificantPunctuation(value) {
		appendUniquePhrase(&p.RequiredLiterals, strings.ToLower(value))
	}
}

func hasSignificantPunctuation(value string) bool {
	runes := []rune(value)
	hasWord := false
	for _, current := range runes {
		if unicode.IsLetter(current) || unicode.IsNumber(current) {
			hasWord = true
			break
		}
	}
	if !hasWord {
		return false
	}
	for index, current := range runes {
		if strings.ContainsRune("+#", current) && index > 0 {
			return true
		}
		if strings.ContainsRune("./&-", current) &&
			(index > 0 || current == '.') && index+1 < len(runes) &&
			(unicode.IsLetter(runes[index+1]) || unicode.IsNumber(runes[index+1])) {
			return true
		}
	}

	return false
}

package searchcore

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

func (p *ParsedQuery) addNegativeModifier(token, lower string) bool {
	switch {
	case strings.HasPrefix(lower, operatorSite):
		appendNonempty(&p.ExcludedDomains, excludedDomainConstraint(token[len(operatorSite):]))
	case strings.HasPrefix(lower, operatorLanguageColon):
		appendNonempty(&p.ExcludedLanguages, strings.ToLower(token[len(operatorLanguageColon):]))
	case strings.HasPrefix(lower, operatorLanguageSlash):
		appendNonempty(&p.ExcludedLanguages, strings.ToLower(token[len(operatorLanguageSlash):]))
	case strings.HasPrefix(lower, operatorInURL):
		appendNonempty(&p.ExcludedInURL, token[len(operatorInURL):])
	case strings.HasPrefix(lower, operatorTLD):
		appendNonempty(&p.ExcludedTLD, strings.ToLower(token[len(operatorTLD):]))
	default:
		return p.addNegativeDocumentModifier(token, lower)
	}

	return true
}

func (p *ParsedQuery) addNegativeDocumentModifier(token, lower string) bool {
	switch {
	case strings.HasPrefix(lower, operatorFileType):
		appendNonempty(
			&p.ExcludedFileTypes,
			strings.ToLower(strings.TrimPrefix(token[len(operatorFileType):], ".")),
		)
	case strings.HasPrefix(lower, operatorAuthor):
		appendNonempty(&p.ExcludedAuthors, token[len(operatorAuthor):])
	case lower == operatorDate:
	default:
		return false
	}
	return true
}

func QueryConditionIdentity(req Request) string {
	var identity strings.Builder
	short := RequiredShortConditions(
		req.SubmittedText(), ParseTextQuery(req.SubmittedText()).Terms, req.RequiredLiterals,
	)
	for _, group := range [][]string{
		short,
		req.RequiredPhrases, req.ExcludedPhrases, req.RequiredLiterals, req.RequiredAdjacent,
		req.ExcludedLiterals, req.ExcludedInURL, req.ExcludedTLD, req.ExcludedFileTypes,
		req.ExcludedLanguages, req.ExcludedAuthors, req.IncludeDomains, req.ExcludeDomains,
	} {
		identity.WriteString(strconv.Itoa(len(group)))
		identity.WriteByte(':')
		for _, value := range group {
			identity.WriteString(strconv.Itoa(len(value)))
			identity.WriteByte(':')
			identity.WriteString(value)
		}
	}

	return identity.String()
}

func mergeQueryConditions(existing, added []string) []string {
	merged := append([]string(nil), existing...)
	for _, value := range added {
		appendUniquePhrase(&merged, value)
	}

	return merged
}

func appendNonempty(values *[]string, value string) {
	if value != "" {
		appendUniquePhrase(values, value)
	}
}

func (p *ParsedQuery) addQueryConditions(token string) bool {
	negative := strings.HasPrefix(token, "-")
	value := strings.TrimPrefix(strings.TrimPrefix(token, "-"), "+")
	if quotedQueryCondition(value) {
		phrase := strings.ToLower(strings.TrimSpace(value[1 : len(value)-1]))
		if negative {
			appendNonempty(&p.ExcludePhrases, phrase)
			return true
		}
		if value[0] == '\'' && len(strings.Fields(phrase)) < 2 {
			return false
		}
		appendNonempty(&p.RequiredPhrases, phrase)
		return false
	}
	if negative && hasJoinedToken(value) {
		appendNonempty(&p.ExcludedLiterals, value)
		return true
	}
	if exactLiteralShape(value) {
		appendNonempty(&p.RequiredLiterals, strings.ToLower(value))
	} else if adjacentLiteralShape(value) {
		appendNonempty(&p.RequiredAdjacent, strings.ToLower(value))
	}

	return false
}

func quotedQueryCondition(value string) bool {
	return len(value) > 1 && (value[0] == '"' || value[0] == '\'') &&
		value[len(value)-1] == value[0]
}

func exactLiteralShape(value string) bool {
	if len(value) > 1 && value[0] == '.' && allLetters(value[1:]) {
		return true
	}
	base := strings.TrimRight(value, "#+")
	if base != "" && base != value && allWordRunes(base) {
		return true
	}
	return dottedNumberLiteral(value)
}

func dottedNumberLiteral(value string) bool {
	parts := strings.Split(value, ".")
	if len(parts) < 2 {
		return false
	}
	for _, part := range parts {
		if part == "" {
			return false
		}
		for _, character := range part {
			if !unicode.IsDigit(character) {
				return false
			}
		}
	}

	return true
}

func adjacentLiteralShape(value string) bool {
	parts := strings.FieldsFunc(value, func(character rune) bool {
		return strings.ContainsRune("-/&", character)
	})
	if len(parts) != 2 || !allWordRunes(parts[0]) || !allWordRunes(parts[1]) {
		return false
	}

	return utf8.RuneCountInString(parts[0]) == 1 || utf8.RuneCountInString(parts[1]) == 1
}

func hasJoinedToken(value string) bool {
	return exactLiteralShape(value) || strings.ContainsAny(value, "-/&.")
}

func allLetters(value string) bool {
	for _, character := range value {
		if !unicode.IsLetter(character) {
			return false
		}
	}

	return true
}

func allWordRunes(value string) bool {
	for _, character := range value {
		if !unicode.IsLetter(character) && !unicode.IsNumber(character) &&
			!unicode.IsMark(character) {
			return false
		}
	}

	return true
}

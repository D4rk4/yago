package searchcore

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/D4rk4/yago/yagonode/internal/querymatch"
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
		return p.addQuotedQueryCondition(value, negative)
	}
	if negative && hasJoinedToken(value) {
		appendNonempty(&p.ExcludedLiterals, value)
		return true
	}
	if querymatch.ExactLiteralShape(value) {
		appendNonempty(&p.RequiredLiterals, strings.ToLower(value))
	} else if adjacentLiteralShape(value) {
		appendNonempty(&p.RequiredAdjacent, strings.ToLower(value))
	}

	return false
}

func (p *ParsedQuery) addQuotedQueryCondition(value string, negative bool) bool {
	phrase := strings.ToLower(strings.TrimSpace(value[1 : len(value)-1]))
	if negative {
		appendNonempty(&p.ExcludePhrases, phrase)
		return true
	}
	if value[0] != '\'' || len(querymatch.SurfaceWords(phrase)) >= 2 {
		appendNonempty(&p.RequiredPhrases, phrase)
	}
	return false
}

func quotedQueryCondition(value string) bool {
	return len(value) > 1 && (value[0] == '"' || value[0] == '\'') &&
		value[len(value)-1] == value[0]
}

func adjacentLiteralShape(value string) bool {
	parts := strings.FieldsFunc(value, func(character rune) bool {
		return strings.ContainsRune("-/&", character)
	})
	if len(parts) != 2 || !querymatch.WordRunesOnly(parts[0]) ||
		!querymatch.WordRunesOnly(parts[1]) {
		return false
	}

	return utf8.RuneCountInString(parts[0]) == 1 || utf8.RuneCountInString(parts[1]) == 1
}

func hasJoinedToken(value string) bool {
	return querymatch.ExactLiteralShape(value) || strings.ContainsAny(value, "-/&.")
}

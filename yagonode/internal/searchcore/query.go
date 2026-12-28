package searchcore

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	operatorLanguageColon = "language:"
	operatorLanguageSlash = "/language/"
	operatorSite          = "site:"
	operatorInURL         = "inurl:"
	operatorTLD           = "tld:"
	operatorFileType      = "filetype:"
	operatorAuthor        = "author:"
	operatorDate          = "/date"
	operatorNear          = "near"
)

type ParsedQuery struct {
	Terms             []string
	ExcludedTerms     []string
	IncludePhrases    []string
	ExcludePhrases    []string
	RequiredPhrases   []string
	RequiredLiterals  []string
	RequiredAdjacent  []string
	ExcludedLiterals  []string
	ExcludedDomains   []string
	ExcludedInURL     []string
	ExcludedTLD       []string
	ExcludedFileTypes []string
	ExcludedLanguages []string
	ExcludedAuthors   []string
	Language          string
	SiteHost          string
	InURL             string
	TLD               string
	FileType          string
	Author            string
	SortByDate        bool
	Near              bool
}

func ParseTextQuery(raw string) ParsedQuery {
	var parsed ParsedQuery
	var words []string
	for _, token := range queryTokens(raw) {
		if parsed.addModifier(token) || parsed.addQueryConditions(token) {
			continue
		}
		words = append(words, normalizeQueryTokenDashes(token))
	}
	parsed.addQueryWords(strings.Join(words, " "))

	return parsed
}

func PositiveQueryTokens(raw string) []string {
	var tokens []string
	for _, token := range queryTokens(raw) {
		var modifier ParsedQuery
		if strings.HasPrefix(token, "-") || modifier.addModifier(token) {
			continue
		}
		tokens = append(tokens, token)
	}

	return tokens
}

func RequestWithParsedQuery(req Request) Request {
	if req.SubmittedQuery == "" && req.Query != "" {
		req.SubmittedQuery = req.Query
	}
	if strings.TrimSpace(req.SubmittedQuery) == "" {
		if len(req.Terms) != 0 {
			req.Query = strings.Join(req.Terms, " ")
		}

		return req
	}
	parsed := ParseTextQuery(req.SubmittedQuery)
	req = requestWithParsedTextConditions(req, parsed)
	req.Query = strings.Join(req.Terms, " ")
	if req.Language == "" {
		req.Language = parsed.Language
	}
	if req.SiteHost == "" {
		req.SiteHost = parsed.SiteHost
	}
	if req.InURL == "" {
		req.InURL = parsed.InURL
	}
	if req.TLD == "" {
		req.TLD = parsed.TLD
	}
	if req.FileType == "" {
		req.FileType = parsed.FileType
	}
	if req.Author == "" {
		req.Author = parsed.Author
	}
	req.SortByDate = req.SortByDate || parsed.SortByDate
	req.Near = req.Near || parsed.Near

	return req
}

func requestWithParsedTextConditions(req Request, parsed ParsedQuery) Request {
	if len(req.Terms) == 0 {
		req.Terms = parsed.Terms
	}
	if len(req.ExcludedTerms) == 0 {
		req.ExcludedTerms = parsed.ExcludedTerms
	}
	if len(req.Phrases) == 0 {
		req.Phrases = parsed.Phrases()
	}
	if len(req.RequiredPhrases) == 0 {
		req.RequiredPhrases = parsed.RequiredPhrases
	}
	if len(req.ExcludedPhrases) == 0 {
		req.ExcludedPhrases = parsed.ExcludePhrases
	}
	if len(req.RequiredLiterals) == 0 {
		req.RequiredLiterals = parsed.RequiredLiterals
	}
	if len(req.RequiredAdjacent) == 0 {
		req.RequiredAdjacent = parsed.RequiredAdjacent
	}
	if len(req.ExcludedLiterals) == 0 {
		req.ExcludedLiterals = parsed.ExcludedLiterals
	}
	req.ExcludedInURL = mergeQueryConditions(req.ExcludedInURL, parsed.ExcludedInURL)
	req.ExcludedTLD = mergeQueryConditions(req.ExcludedTLD, parsed.ExcludedTLD)
	req.ExcludedFileTypes = mergeQueryConditions(req.ExcludedFileTypes, parsed.ExcludedFileTypes)
	req.ExcludedLanguages = mergeQueryConditions(req.ExcludedLanguages, parsed.ExcludedLanguages)
	req.ExcludedAuthors = mergeQueryConditions(req.ExcludedAuthors, parsed.ExcludedAuthors)
	req.ExcludeDomains = mergeQueryConditions(req.ExcludeDomains, parsed.ExcludedDomains)
	for index, domain := range req.ExcludeDomains {
		req.ExcludeDomains[index] = excludedDomainConstraint(domain)
	}

	return req
}

func (p *ParsedQuery) addModifier(token string) bool {
	if strings.HasPrefix(token, `"`) || strings.HasPrefix(token, "'") {
		return false
	}
	negative := strings.HasPrefix(token, "-")
	token = strings.TrimPrefix(token, "-")
	if token == "" {
		return false
	}

	lower := strings.ToLower(token)
	if negative {
		return p.addNegativeModifier(token, lower)
	}
	switch {
	case lower == operatorDate:
		p.SortByDate = true
	case lower == operatorNear:
		p.Near = true
	case strings.HasPrefix(lower, operatorLanguageColon):
		p.Language = strings.ToLower(token[len(operatorLanguageColon):])
	case strings.HasPrefix(lower, operatorLanguageSlash):
		p.Language = strings.ToLower(token[len(operatorLanguageSlash):])
	case strings.HasPrefix(lower, operatorSite):
		p.SiteHost = normalizeDomainConstraint(token[len(operatorSite):])
	case strings.HasPrefix(lower, operatorInURL):
		p.InURL = token[len(operatorInURL):]
	case strings.HasPrefix(lower, operatorTLD):
		p.TLD = strings.ToLower(token[len(operatorTLD):])
	case strings.HasPrefix(lower, operatorFileType):
		p.FileType = strings.ToLower(strings.TrimPrefix(token[len(operatorFileType):], "."))
	case strings.HasPrefix(lower, operatorAuthor):
		p.Author = token[len(operatorAuthor):]
	default:
		return false
	}

	return true
}

func queryTokens(raw string) []string {
	var (
		tokens []string
		token  strings.Builder
		quote  rune
	)
	negativeUnclosed := false
	for index, r := range raw {
		switch {
		case quote != 0:
			token.WriteRune(r)
			if r == quote && queryQuoteCloses(raw, index) {
				quote = 0
			}
		case queryQuoteOpens(raw, index, token.String()):
			quote = r
			token.WriteRune(r)
		case isQueryQuote(r) && token.String() == "-":
			negativeUnclosed = true
		case r == '"' || (r == '\'' && token.Len() == 0):
			continue
		case isQuerySpace(r):
			tokens = appendToken(tokens, &token)
		default:
			if negativeUnclosed && token.Len() == 0 {
				token.WriteByte('-')
			}
			token.WriteRune(r)
		}
	}

	return appendToken(tokens, &token)
}

func isQueryQuote(r rune) bool {
	return r == '"' || r == '\''
}

func queryQuoteOpens(raw string, position int, preceding string) bool {
	quote, _ := utf8.DecodeRuneInString(raw[position:])
	if !isQueryQuote(quote) || (preceding != "" && preceding != "-" && preceding != "+") {
		return false
	}

	return queryHasClosingQuote(raw, position, quote)
}

func queryHasClosingQuote(raw string, opening int, quote rune) bool {
	_, width := utf8.DecodeRuneInString(raw[opening:])
	for offset, character := range raw[opening+width:] {
		if character != quote {
			continue
		}
		position := opening + width + offset
		if queryQuoteCloses(raw, position) {
			return true
		}
		if quote == '\'' {
			return false
		}
	}

	return false
}

func queryQuoteCloses(raw string, position int) bool {
	_, width := utf8.DecodeRuneInString(raw[position:])
	remaining := raw[position+width:]
	if remaining == "" {
		return true
	}
	next, _ := utf8.DecodeRuneInString(remaining)

	return unicode.IsSpace(next) || unicode.IsPunct(next)
}

func appendToken(tokens []string, token *strings.Builder) []string {
	value := strings.TrimSpace(token.String())
	token.Reset()
	if value != "" {
		tokens = append(tokens, value)
	}

	return tokens
}

func isQuerySpace(r rune) bool {
	return r == ' ' || r == '\n' || r == '\r' || r == '\t'
}

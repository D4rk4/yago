package searchcore

import "strings"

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
	Terms                []string
	ExcludedTerms        []string
	IncludePhrases       []string
	ExcludePhrases       []string
	RequiredPhrases      []string
	RequiredLiterals     []string
	ExcludedDomains      []string
	unsupportedModifiers []string
	Language             string
	SiteHost             string
	InURL                string
	TLD                  string
	FileType             string
	Author               string
	SortByDate           bool
	Near                 bool
}

func ParseTextQuery(raw string) ParsedQuery {
	var parsed ParsedQuery
	var words []string
	for _, token := range queryTokens(raw) {
		if !parsed.addModifier(token) {
			parsed.addQueryConditions(token)
			words = append(words, normalizeQueryTokenDashes(token))
		}
	}
	parsed.addQueryWords(strings.Join(words, " "))

	return parsed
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
	for _, domain := range parsed.ExcludedDomains {
		appendUniquePhrase(&req.ExcludeDomains, domain)
	}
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
		p.SiteHost = token[len(operatorSite):]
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
	for _, r := range raw {
		switch {
		case quote != 0:
			token.WriteRune(r)
			if r == quote {
				quote = 0
			}
		case (r == '"' || r == '\'') &&
			(token.Len() == 0 || token.String() == "-" || token.String() == "+"):
			quote = r
			token.WriteRune(r)
		case isQuerySpace(r):
			tokens = appendToken(tokens, &token)
		default:
			token.WriteRune(r)
		}
	}

	return appendToken(tokens, &token)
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

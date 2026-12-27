package searchindex

import (
	"slices"
	"strings"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/filetypeclass"
	"github.com/D4rk4/yago/yagonode/internal/querymatch"
	"github.com/D4rk4/yago/yagonode/internal/sitehost"
)

func dottedCandidateRequest(req SearchRequest, literal string) SearchRequest {
	alternative := req
	parts := strings.Split(literal, ".")
	terms := make([]string, 0, len(req.Terms))
	inserted := false
	for index := 0; index < len(req.Terms); {
		if index+len(parts) <= len(req.Terms) &&
			slices.Equal(req.Terms[index:index+len(parts)], parts) {
			terms = append(terms, literal)
			index += len(parts)
			inserted = true
			continue
		}
		terms = append(terms, req.Terms[index])
		index++
	}
	if !inserted {
		terms = append(terms, literal)
	}
	alternative.Query = strings.Join(terms, " ")
	alternative.Terms = terms
	alternative.JoinedAlternatives = nil
	alternative.RequiredLiterals = nil
	alternative.ExpansionTerms = nil

	return alternative
}

func uniqueQueryWords(words []string) []string {
	var unique []string
	for _, word := range words {
		if !slices.Contains(unique, word) {
			unique = append(unique, word)
		}
	}

	return unique
}

func hasRequiredTextConditions(req SearchRequest) bool {
	return len(req.RequiredPhrases) > 0 || len(req.ExcludedPhrases) > 0 ||
		len(req.RequiredLiterals) > 0 || len(req.RequiredAdjacent) > 0 ||
		len(req.ExcludedLiterals) > 0 || len(req.RequiredShortTerms) > 0
}

func hasExcludedMetadata(req SearchRequest) bool {
	return len(req.ExcludedInURL) > 0 || len(req.ExcludedTLD) > 0 ||
		len(req.ExcludedFileTypes) > 0 || len(req.ExcludedLanguages) > 0 ||
		len(req.ExcludedAuthors) > 0
}

func documentSatisfiesExcludedMetadata(
	doc documentstore.Document,
	req SearchRequest,
	host string,
) bool {
	for _, value := range req.ExcludedInURL {
		if value != "" &&
			strings.Contains(strings.ToLower(documentURL(doc)), strings.ToLower(value)) {
			return false
		}
	}
	for _, value := range req.ExcludedTLD {
		if value != "" && sitehost.Under(host, value) {
			return false
		}
	}
	return documentSatisfiesExcludedAttributes(doc, req)
}

func documentSatisfiesExcludedAttributes(doc documentstore.Document, req SearchRequest) bool {
	for _, value := range req.ExcludedFileTypes {
		if value != "" && filetypeclass.Matches(documentURL(doc), doc.ContentType, value) {
			return false
		}
	}
	for _, value := range req.ExcludedLanguages {
		if value != "" && strings.EqualFold(doc.Language, value) {
			return false
		}
	}
	return documentSatisfiesExcludedAuthors(doc, req.ExcludedAuthors)
}

func documentSatisfiesExcludedAuthors(doc documentstore.Document, authors []string) bool {
	for _, value := range authors {
		if value != "" &&
			strings.Contains(strings.ToLower(doc.Metadata["author"]), strings.ToLower(value)) {
			return false
		}
	}
	return true
}

func documentSatisfiesTextConditions(doc documentstore.Document, req SearchRequest) bool {
	fields := make([]string, 0, 2+len(doc.Headings)+len(doc.Inlinks))
	fields = append(fields, doc.Title, doc.ExtractedText)
	fields = append(fields, doc.Headings...)
	for _, anchor := range doc.Inlinks {
		fields = append(fields, anchor.Text)
	}

	return fieldsSatisfyRequiredConditions(fields, req) &&
		fieldsSatisfyExcludedConditions(fields, req)
}

func fieldsSatisfyRequiredConditions(fields []string, req SearchRequest) bool {
	for _, phrase := range req.RequiredPhrases {
		if !querymatch.AnyFieldMatchesPhrase(fields, phrase) {
			return false
		}
	}
	for _, literal := range req.RequiredLiterals {
		if !querymatch.AnyFieldMatchesLiteral(fields, literal) {
			return false
		}
	}
	for _, adjacent := range req.RequiredAdjacent {
		if !querymatch.AnyFieldMatchesPhrase(fields, adjacent) {
			return false
		}
	}
	for _, term := range req.RequiredShortTerms {
		if !querymatch.AnyFieldMatchesBareWord(fields, term) {
			return false
		}
	}

	return true
}

func fieldsSatisfyExcludedConditions(fields []string, req SearchRequest) bool {
	for _, phrase := range req.ExcludedPhrases {
		if querymatch.AnyFieldMatchesPhrase(fields, phrase) {
			return false
		}
	}
	for _, literal := range req.ExcludedLiterals {
		joinedWords := querymatch.SurfaceWords(literal)
		if len(joinedWords) > 1 && querymatch.AnyFieldMatchesPhrase(fields, literal) ||
			len(joinedWords) <= 1 && querymatch.AnyFieldMatchesLiteral(fields, literal) {
			return false
		}
	}

	return true
}

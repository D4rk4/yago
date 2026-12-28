package searchcore

import "github.com/D4rk4/yago/yagonode/internal/querymatch"

func HasVisibleQueryConditions(req Request) bool {
	short := RequiredShortConditions(req.SubmittedText(), req.Terms, req.RequiredLiterals)
	return len(req.RequiredPhrases) > 0 || len(req.ExcludedPhrases) > 0 ||
		len(req.RequiredLiterals) > 0 || len(req.RequiredAdjacent) > 0 ||
		len(req.ExcludedLiterals) > 0 || len(short) > 0
}

func ResultSatisfiesVisibleConditions(req Request, result Result) bool {
	return TextSatisfiesQueryConditions(req, []string{result.Title, result.Snippet})
}

func TextSatisfiesQueryConditions(req Request, fields []string) bool {
	for _, term := range RequiredShortConditions(
		req.SubmittedText(), req.Terms, req.RequiredLiterals,
	) {
		if !querymatch.AnyFieldMatchesBareWord(fields, term) {
			return false
		}
	}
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
	return !textHasExclusion(req, fields)
}

func ResultHasVisibleExclusion(req Request, result Result) bool {
	return textHasExclusion(req, []string{result.Title, result.Snippet})
}

func textHasExclusion(req Request, fields []string) bool {
	for _, phrase := range req.ExcludedPhrases {
		if querymatch.AnyFieldMatchesPhrase(fields, phrase) {
			return true
		}
	}
	for _, literal := range req.ExcludedLiterals {
		if querymatch.AnyFieldMatchesExcludedLiteral(fields, literal) {
			return true
		}
	}

	return false
}

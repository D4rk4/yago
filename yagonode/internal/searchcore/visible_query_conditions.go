package searchcore

import "github.com/D4rk4/yago/yagonode/internal/querymatch"

func HasVisibleQueryConditions(req Request) bool {
	short := RequiredShortConditions(req.SubmittedText(), req.Terms, req.RequiredLiterals)
	return len(req.RequiredPhrases) > 0 || len(req.ExcludedPhrases) > 0 ||
		len(req.RequiredLiterals) > 0 || len(req.RequiredAdjacent) > 0 ||
		len(req.ExcludedLiterals) > 0 || len(short) > 0
}

func ResultSatisfiesVisibleConditions(req Request, result Result) bool {
	short := RequiredShortConditions(req.SubmittedText(), req.Terms, req.RequiredLiterals)
	return resultSatisfiesVisibleConditions(req, result, short)
}

func resultSatisfiesVisibleConditions(req Request, result Result, short []string) bool {
	fields := []string{result.Title, result.Snippet}
	for _, term := range short {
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
	return !ResultHasVisibleExclusion(req, result)
}

func ResultHasVisibleExclusion(req Request, result Result) bool {
	fields := []string{result.Title, result.Snippet}
	for _, phrase := range req.ExcludedPhrases {
		if querymatch.AnyFieldMatchesPhrase(fields, phrase) {
			return true
		}
	}
	for _, literal := range req.ExcludedLiterals {
		if len(querymatch.SurfaceWords(literal)) > 1 &&
			querymatch.AnyFieldMatchesPhrase(fields, literal) ||
			len(querymatch.SurfaceWords(literal)) <= 1 &&
				querymatch.AnyFieldMatchesLiteral(fields, literal) {
			return true
		}
	}

	return false
}

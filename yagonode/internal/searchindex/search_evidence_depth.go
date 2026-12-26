package searchindex

const maximumSearchEvidenceCandidates = 5 * maximumSearchEvidenceResults

func searchEvidenceDepthReached(
	req SearchRequest,
	candidates []SearchResult,
	inspected int,
	kept int,
) bool {
	if inspected == 0 || inspected%maximumSearchEvidenceResults != 0 {
		return false
	}
	if kept >= maximumSearchEvidenceResults || inspected >= maximumSearchEvidenceCandidates {
		return true
	}
	for _, candidate := range candidates[inspected:] {
		if requiresRelaxedPassage(req, candidate) {
			return false
		}
	}

	return true
}

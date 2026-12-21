package searchindex

import (
	"context"
	"sort"

	"github.com/blevesearch/bleve/v2/search"
)

type TextQueryEvidence struct {
	Start int
	End   int
}

type textQueryLocation struct {
	requirement int
	start       int
	end         int
}

func FindTextQueryEvidence(
	ctx context.Context,
	text string,
	terms []string,
	language string,
) (TextQueryEvidence, bool) {
	if text == "" || len(terms) == 0 || ctx.Err() != nil {
		return TextQueryEvidence{}, false
	}
	analyzers := []string{detectDocumentAnalyzer(text, "")}
	if hinted, found := analyzerFromLangHint(language); found {
		analyzers = append(analyzers, hinted)
	}
	analyzers = append(analyzers, standardTextAnalyzer)
	seen := map[string]struct{}{}
	for _, analyzer := range analyzers {
		if _, exists := seen[analyzer]; exists {
			continue
		}
		seen[analyzer] = struct{}{}
		matcher := newStoredEvidenceMatcher(SearchRequest{Terms: terms}, analyzer)
		field, err := scanStoredFieldEvidence(ctx, matcher, []string{text}, true)
		if err != nil {
			return TextQueryEvidence{}, false
		}
		if evidence, found := minimumTargetTextQueryEvidence(
			text,
			matcher,
			field.targetTerms,
		); found {
			return evidence, true
		}
	}

	return TextQueryEvidence{}, false
}

func minimumTargetTextQueryEvidence(
	text string,
	matcher *storedEvidenceMatcher,
	locations map[int]search.Locations,
) (TextQueryEvidence, bool) {
	flat := make([]textQueryLocation, 0, len(matcher.targets))
	for target := range matcher.targets {
		for _, location := range locations[target] {
			if location == nil || location.End <= location.Start ||
				location.End > uint64(len(text)) {
				continue
			}
			flat = append(flat, textQueryLocation{
				requirement: target,
				start:       len(text[:location.Start]),
				end:         len(text[:location.End]),
			})
		}
	}
	sort.Slice(flat, func(left int, right int) bool {
		if flat[left].start != flat[right].start {
			return flat[left].start < flat[right].start
		}

		return flat[left].end < flat[right].end
	})

	return tightestTextQueryEvidence(flat, newTextQueryQuorumWindow(matcher), len(text))
}

func tightestTextQueryEvidence(
	flat []textQueryLocation,
	quorum *textQueryQuorumWindow,
	textLength int,
) (TextQueryEvidence, bool) {
	left := 0
	best := TextQueryEvidence{}
	bestSpan := textLength + 1
	maximumEnds := make([]int, 0, len(flat))
	for right, location := range flat {
		quorum.enter(location.requirement)
		for len(maximumEnds) > 0 && flat[maximumEnds[len(maximumEnds)-1]].end <= location.end {
			maximumEnds = maximumEnds[:len(maximumEnds)-1]
		}
		maximumEnds = append(maximumEnds, right)
		for quorum.satisfied() {
			end := flat[maximumEnds[0]].end
			if span := end - flat[left].start; span < bestSpan {
				bestSpan = span
				best = TextQueryEvidence{Start: flat[left].start, End: end}
			}
			if maximumEnds[0] == left {
				maximumEnds = maximumEnds[1:]
			}
			quorum.leave(flat[left].requirement)
			left++
		}
	}

	return best, bestSpan <= textLength
}

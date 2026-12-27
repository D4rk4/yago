package searchlocal

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/D4rk4/yago/yagonode/internal/searchindex"
)

const candidateFusionK = 60

func (s localSearcher) searchCandidates(
	ctx context.Context,
	req searchindex.SearchRequest,
) (searchindex.SearchResultSet, error) {
	originalLimit := req.MaxResults
	evidence, deferredEvidence := s.index.(searchindex.SearchEvidenceSource)
	if deferredEvidence {
		req.CandidateOnly = true
	}
	minimum := relaxedMinimumTermMatches(req)
	if !deferredEvidence {
		minimum = 0
	}
	strictRequest := req
	if minimum > 0 && req.WithFacets {
		strictRequest.WithFacets = false
	}
	strict, err := s.index.Search(ctx, strictRequest)
	if err != nil {
		return searchindex.SearchResultSet{}, fmt.Errorf("strict candidates: %w", err)
	}
	if candidateBranchComplete(strict, minimum, originalLimit, req.WithFacets) {
		strict.Results = limitCandidateResults(strict.Results, originalLimit)
		return finishCandidateBranch(ctx, evidence, deferredEvidence, strictRequest, strict)
	}

	relaxedRequest := req
	relaxedRequest.MinimumTermMatches = minimum
	relaxedRequest.Relaxed = true
	relaxed, err := s.index.Search(ctx, relaxedRequest)
	if err != nil {
		strict.Results = limitCandidateResults(strict.Results, originalLimit)
		retained, evidenceErr := finishCandidateEvidence(
			ctx, evidence, deferredEvidence, strictRequest, strict,
		)

		return retained, errors.Join(fmt.Errorf("relaxed candidates: %w", err), evidenceErr)
	}

	set := fuseCandidateSets(strict, relaxed, originalLimit)
	set = markPartialCandidateUnion(set, relaxed.Partial)

	return finishCandidateBranch(ctx, evidence, deferredEvidence, relaxedRequest, set)
}

func candidateBranchComplete(
	strict searchindex.SearchResultSet,
	minimum, limit int,
	facets bool,
) bool {
	return strict.Partial || minimum == 0 || strictCandidateWindowFilled(strict, limit, facets)
}

func markPartialCandidateUnion(
	set searchindex.SearchResultSet,
	partial bool,
) searchindex.SearchResultSet {
	if partial {
		set.Total = len(set.Results)
		set.TotalLowerBound = true
		set.Partial = true
	}
	return set
}

func finishCandidateBranch(
	ctx context.Context,
	evidence searchindex.SearchEvidenceSource,
	deferred bool,
	req searchindex.SearchRequest,
	set searchindex.SearchResultSet,
) (searchindex.SearchResultSet, error) {
	retained, err := finishCandidateEvidence(ctx, evidence, deferred, req, set)
	if set.Partial {
		return retained, errors.Join(searchindex.ErrCompleteSearchBudgetExceeded, err)
	}
	return retained, err
}

func finishCandidateEvidence(
	ctx context.Context,
	evidence searchindex.SearchEvidenceSource,
	deferred bool,
	req searchindex.SearchRequest,
	set searchindex.SearchResultSet,
) (searchindex.SearchResultSet, error) {
	if !deferred {
		return set, nil
	}
	req.CandidateOnly = false
	results, err := evidence.SearchEvidence(ctx, req, set.Results)
	if err != nil {
		return searchindex.SearchResultSet{}, fmt.Errorf("search evidence: %w", err)
	}
	set.Results = validatedCandidateEvidence(results, req)

	return set, nil
}

func validatedCandidateEvidence(
	results []searchindex.SearchResult,
	req searchindex.SearchRequest,
) []searchindex.SearchResult {
	validated := results[:0]
	for _, result := range results {
		if (req.Relaxed || req.MinimumTermMatches > 0) && result.StrictRank == 0 &&
			!result.EvidenceReady {
			continue
		}
		validated = append(validated, result)
	}

	return validated
}

func limitCandidateResults(
	results []searchindex.SearchResult,
	limit int,
) []searchindex.SearchResult {
	if limit >= 0 && len(results) > limit {
		return results[:limit]
	}

	return results
}

func distinctCandidateTerms(req searchindex.SearchRequest) map[string]struct{} {
	terms := req.Terms
	if len(terms) == 0 {
		terms = strings.Fields(req.Query)
	}
	distinct := make(map[string]struct{}, len(terms))
	for _, term := range terms {
		term = strings.TrimSpace(strings.ToLower(term))
		if term != "" {
			distinct[term] = struct{}{}
		}
	}

	return distinct
}

func relaxedMinimumTermMatches(req searchindex.SearchRequest) int {
	if req.Fuzzy || req.Near || req.Relaxed || req.MinimumTermMatches > 0 {
		return 0
	}
	count := len(distinctCandidateTerms(req))
	if count < 3 {
		return 0
	}
	minimum := int(math.Ceil(float64(count) * 0.6))

	return max(1, min(count-1, minimum))
}

func fuseCandidateSets(
	strict searchindex.SearchResultSet,
	relaxed searchindex.SearchResultSet,
	limit int,
) searchindex.SearchResultSet {
	results := make([]searchindex.SearchResult, 0, len(strict.Results)+len(relaxed.Results))
	positions := make(map[string]int, cap(results))
	weights := make(map[string]float64, cap(results))
	addCandidateBranch(&results, positions, weights, strict.Results, true)
	addCandidateBranch(&results, positions, weights, relaxed.Results, false)
	for identity, position := range positions {
		results[position].Score = weights[identity]
	}
	slices.SortStableFunc(results, func(left, right searchindex.SearchResult) int {
		return cmp.Or(
			cmp.Compare(min(1, right.StrictRank), min(1, left.StrictRank)),
			cmp.Compare(right.Score, left.Score),
			strings.Compare(candidateIdentity(left), candidateIdentity(right)),
		)
	})
	if limit >= 0 && len(results) > limit {
		results = results[:limit]
	}

	return searchindex.SearchResultSet{
		Results:         results,
		Total:           max(relaxed.Total, len(results)),
		TotalLowerBound: strict.TotalLowerBound || relaxed.TotalLowerBound,
		Facets:          relaxed.Facets,
	}
}

func addCandidateBranch(
	results *[]searchindex.SearchResult,
	positions map[string]int,
	weights map[string]float64,
	branch []searchindex.SearchResult,
	strict bool,
) {
	seen := make(map[string]struct{}, len(branch))
	for position, result := range branch {
		identity := candidateIdentity(result)
		if _, found := seen[identity]; found {
			continue
		}
		seen[identity] = struct{}{}
		resultPosition, found := positions[identity]
		if !found {
			resultPosition = len(*results)
			positions[identity] = resultPosition
			*results = append(*results, result)
		}
		stored := &(*results)[resultPosition]
		if strict {
			stored.StrictScore = result.Score
			stored.StrictRank = position + 1
		} else {
			stored.RelaxedScore = result.Score
			stored.RelaxedRank = position + 1
		}
		weights[identity] += 1 / float64(candidateFusionK+position+1)
	}
}

func candidateIdentity(result searchindex.SearchResult) string {
	if result.DocumentID != "" {
		return "document:" + result.DocumentID
	}

	return "url:" + result.URL
}

package searchindex

import (
	"context"
	"errors"
	"fmt"

	"github.com/blevesearch/bleve/v2/search"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

const maximumSearchEvidenceResults = 10

func (b *BleveMemoryIndex) SearchEvidence(
	ctx context.Context,
	req SearchRequest,
	results []SearchResult,
) ([]SearchResult, error) {
	documents := make([]documentstore.Document, len(results))
	found := make([]bool, len(results))
	b.mu.RLock()
	for index, result := range results {
		documents[index], found[index] = b.documents[result.DocumentID]
	}
	b.mu.RUnlock()

	return searchEvidenceResults(ctx, req, results, func(index int) (
		documentstore.Document,
		bool,
		error,
	) {
		return documents[index], found[index], nil
	})
}

func (b *BleveDiskIndex) SearchEvidence(
	ctx context.Context,
	req SearchRequest,
	results []SearchResult,
) ([]SearchResult, error) {
	b.mu.RLock()
	closed := b.closed
	b.mu.RUnlock()
	if closed {
		return nil, fmt.Errorf("search index closed")
	}
	if documents, ok := b.documents.(documentstore.DocumentSetDirectory); ok {
		return searchEvidenceResults(
			ctx, req, results, searchEvidenceDocumentGroups(ctx, results, documents),
		)
	}

	enriched, err := searchEvidenceResults(ctx, req, results, func(index int) (
		documentstore.Document,
		bool,
		error,
	) {
		doc, found, loadErr := b.documents.Document(ctx, results[index].DocumentID)
		if loadErr != nil {
			return documentstore.Document{}, false, fmt.Errorf(
				"load stored search evidence: %w",
				loadErr,
			)
		}

		return doc, found, nil
	})

	return enriched, err
}

func searchEvidenceResults(
	ctx context.Context,
	req SearchRequest,
	results []SearchResult,
	document func(int) (documentstore.Document, bool, error),
) ([]SearchResult, error) {
	req.CandidateOnly = false
	enriched, processed, err := inspectSearchEvidence(ctx, req, results, document)
	if err != nil {
		return nil, err
	}
	rescoreStoredQuotedPhrases(enriched, req)
	tail := results[processed:]
	admitted := len(enriched) + safeEvidenceTailLength(tail, req)
	enriched = append(enriched, tail...)
	if processed == len(results) && req.IncludePositions {
		rescoreStoredProximity(enriched, req)
	}
	logSearchEvidenceCoverage(ctx, len(results), processed, admitted)

	return enriched, nil
}

func inspectSearchEvidence(
	ctx context.Context,
	req SearchRequest,
	candidates []SearchResult,
	document func(int) (documentstore.Document, bool, error),
) ([]SearchResult, int, error) {
	proven := make([]SearchResult, 0, len(candidates))
	inspected := 0
	for inspected < len(candidates) && ctx.Err() == nil &&
		!searchEvidenceDepthReached(req, candidates, inspected, len(proven)) {
		mapped, found, err := searchEvidenceResult(
			ctx, req, candidates[inspected], inspected, document,
		)
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			break
		}
		if err != nil {
			return nil, inspected, err
		}
		inspected++
		if found {
			proven = append(proven, mapped)
		}
	}

	return proven, inspected, nil
}

func searchEvidenceResult(
	ctx context.Context,
	req SearchRequest,
	candidate SearchResult,
	index int,
	document func(int) (documentstore.Document, bool, error),
) (SearchResult, bool, error) {
	doc, found, err := document(index)
	if err != nil {
		return SearchResult{}, false, fmt.Errorf("load search evidence document: %w", err)
	}
	if !found || !documentSatisfiesTextConditions(doc, req) {
		return SearchResult{}, false, nil
	}
	evidenceRequest := req
	if candidate.StrictRank > 0 {
		evidenceRequest.MinimumTermMatches = 0
		evidenceRequest.Relaxed = false
	}
	mapped, err := storedEvidenceResult(ctx, evidenceRequest, candidate, doc)
	if err != nil {
		return SearchResult{}, false, err
	}
	if requiresRelaxedPassage(req, candidate) && !mapped.relaxedPassageEvidence {
		return SearchResult{}, false, nil
	}

	return mapped, true, nil
}

func storedEvidenceResult(
	ctx context.Context,
	req SearchRequest,
	candidate SearchResult,
	doc documentstore.Document,
) (SearchResult, error) {
	fields := map[string]interface{}{}
	if candidate.Analyzer != "" {
		fields[documentAnalyzerField] = candidate.Analyzer
	}
	hit := &search.DocumentMatch{
		ID:     candidate.DocumentID,
		Score:  candidate.Score,
		Fields: fields,
	}
	mapped, err := searchResultFromStoredEvidence(ctx, hit, doc, req)
	if err != nil {
		return SearchResult{}, err
	}
	mapped.Explanation = candidate.Explanation
	mapped.FieldScores = candidate.FieldScores
	mapped.StrictScore = candidate.StrictScore
	mapped.StrictRank = candidate.StrictRank
	mapped.RelaxedScore = candidate.RelaxedScore
	mapped.RelaxedRank = candidate.RelaxedRank

	return mapped, nil
}

func safeEvidenceTailLength(tail []SearchResult, req SearchRequest) int {
	length := 0
	for _, candidate := range tail {
		if !requiresRelaxedPassage(req, candidate) {
			length++
		}
	}

	return length
}

func requiresRelaxedPassage(req SearchRequest, candidate SearchResult) bool {
	return (req.Relaxed || req.MinimumTermMatches > 0) && candidate.StrictRank == 0
}

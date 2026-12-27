package searchindex

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/blevesearch/bleve/v2"
)

func (b *BleveDiskIndex) searchTextConditionHits(
	ctx context.Context,
	req SearchRequest,
	indexedDocuments int,
) (SearchResultSet, []string, error) {
	return b.searchTextConditionHitsWithin(ctx, req, indexedDocuments, completeDiskSearchMaximumHits)
}

func (b *BleveDiskIndex) searchTextConditionHitsWithin(
	ctx context.Context,
	req SearchRequest,
	indexedDocuments int,
	maximumHits int,
) (SearchResultSet, []string, error) {
	searchContext, cancel := context.WithTimeoutCause(
		ctx, completeDiskSearchMaximumDuration, ErrCompleteSearchBudgetExceeded,
	)
	defer cancel()
	results := make([]SearchResult, 0, min(req.MaxResults, indexedDocuments))
	facets := newFacetCollector(req.WithFacets)
	var orphans []string
	var searchAfter []string
	matched := indexedDocuments
	total := 0
	offset := 0
	partial := false
	for offset < matched {
		if offset >= maximumHits {
			partial = true
			break
		}
		pageSize := min(completeDiskSearchPageHits, matched-offset, maximumHits-offset)
		page, err := b.textConditionPage(searchContext, req, pageSize, searchAfter)
		if err != nil {
			if errors.Is(context.Cause(searchContext), ErrCompleteSearchBudgetExceeded) {
				partial = true
				break
			}
			return SearchResultSet{}, nil, err
		}
		matched = bleveDocumentCount(page.Total)
		if err := completeSearchPageProgress(offset, matched, len(page.Hits), pageSize); err != nil {
			return SearchResultSet{}, nil, err
		}
		if len(page.Hits) == 0 {
			break
		}
		for _, hit := range page.Hits {
			if errors.Is(context.Cause(searchContext), ErrCompleteSearchBudgetExceeded) {
				partial = true
				break
			}
			projection, found, err := b.loadSearchHitProjection(searchContext, hit, req)
			if err != nil {
				if errors.Is(context.Cause(searchContext), ErrCompleteSearchBudgetExceeded) {
					partial = true
					break
				}
				return SearchResultSet{}, nil, fmt.Errorf("load search document: %w", err)
			}
			if !found {
				orphans = append(orphans, hit.ID)
				continue
			}
			if !allowsDocument(projection.document, req) {
				continue
			}
			facets.observe(projection.document)
			total++
			if total > req.MaxResults && !req.WithFacets {
				rescoreStoredQuotedPhrasePrefix(results, req)
				rescoreStoredProximity(results, req)
				return SearchResultSet{Results: results, Total: total, TotalLowerBound: true}, orphans, nil
			}
			if len(results) < req.MaxResults {
				mapped, err := projection.result(searchContext, hit, req)
				if err != nil {
					if errors.Is(context.Cause(searchContext), ErrCompleteSearchBudgetExceeded) {
						partial = true
						break
					}
					return SearchResultSet{}, nil, err
				}
				results = append(results, mapped)
			}
		}
		if partial {
			break
		}
		offset += len(page.Hits)
		last := page.Hits[len(page.Hits)-1]
		searchAfter = []string{strconv.FormatFloat(last.Score, 'g', -1, 64), last.ID}
	}
	rescoreStoredQuotedPhrasePrefix(results, req)
	rescoreStoredProximity(results, req)
	if partial {
		return SearchResultSet{Results: results, Total: len(results), TotalLowerBound: true, Partial: true}, orphans, nil
	}

	return SearchResultSet{Results: results, Total: total, Facets: facets.groups()}, orphans, nil
}

func (b *BleveDiskIndex) textConditionPage(
	ctx context.Context,
	req SearchRequest,
	pageSize int,
	searchAfter []string,
) (*bleve.SearchResult, error) {
	query := bleveSearchQuery(req, b.multilingual, b.analyzerScope)
	request := bleve.NewSearchRequest(withBleveSearchDeadline(req, query))
	request.Size = pageSize
	request.SortBy([]string{"-_score", "_id"})
	request.SetSearchAfter(searchAfter)
	request.Explain = req.Explain || req.IncludeFieldScores
	request.Fields = storedSearchFields(req, b.storedCandidates)
	page, err := b.readSearchPage(bleveFieldScoreSearchContext(ctx, req), request)
	if err != nil {
		return nil, fmt.Errorf("search documents: %w", bleveSearchOperationError(ctx, err))
	}
	if err := bleveSearchCompletionError(ctx, page); err != nil {
		return nil, fmt.Errorf("search documents: %w", err)
	}

	return page, nil
}

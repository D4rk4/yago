package searchindex

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/search"
)

func (b *BleveDiskIndex) searchTextConditionHits(
	ctx context.Context,
	req SearchRequest,
	indexedDocuments int,
) (SearchResultSet, []string, error) {
	return b.searchTextConditionHitsWithin(
		ctx,
		req,
		indexedDocuments,
		completeDiskSearchMaximumHits,
	)
}

func (b *BleveDiskIndex) searchTextConditionHitsWithin(
	ctx context.Context,
	req SearchRequest,
	indexedDocuments int,
	maximumHits int,
) (SearchResultSet, []string, error) {
	searchContext, cancel := context.WithTimeoutCause(
		ctx, textConditionScanBudget(ctx, time.Now()), ErrCompleteSearchBudgetExceeded,
	)
	defer cancel()
	scan := textConditionScan{
		results:        make([]SearchResult, 0, min(req.MaxResults, indexedDocuments)),
		facets:         newFacetCollector(req.WithFacets),
		maximumResults: req.MaxResults,
	}
	var searchAfter []string
	matched := indexedDocuments
	for offset := 0; offset < matched; {
		if offset >= maximumHits {
			scan.partial = true
			break
		}
		pageSize := min(completeDiskSearchPageHits, matched-offset, maximumHits-offset)
		page, err := b.textConditionPage(searchContext, req, pageSize, searchAfter)
		if err != nil {
			done, pageErr := scan.pageError(searchContext, err)
			if done {
				break
			}
			return SearchResultSet{}, nil, pageErr
		}
		matched = bleveDocumentCount(page.Total)
		scan.countUnfinishable = req.WithFacets && matched > maximumHits
		if err := completeSearchPageProgress(
			offset,
			matched,
			len(page.Hits),
			pageSize,
		); err != nil {
			return SearchResultSet{}, nil, err
		}
		if len(page.Hits) == 0 {
			break
		}
		done, err := b.collectTextConditionPage(searchContext, req, page, &scan)
		if err != nil {
			return SearchResultSet{}, nil, err
		}
		if done {
			break
		}
		offset += len(page.Hits)
		last := page.Hits[len(page.Hits)-1]
		searchAfter = []string{strconv.FormatFloat(last.Score, 'g', -1, 64), last.ID}
	}
	rescoreStoredQuotedPhrasePrefix(scan.results, req)
	rescoreStoredProximity(scan.results, req)
	return scan.result(), scan.orphans, nil
}

func (scan *textConditionScan) result() SearchResultSet {
	if scan.partial {
		return SearchResultSet{
			Results:         scan.results,
			Total:           len(scan.results),
			TotalLowerBound: true,
			Partial:         len(scan.results) < scan.maximumResults,
		}
	}
	if scan.lookahead {
		return SearchResultSet{
			Results:         scan.results,
			Total:           len(scan.results),
			TotalLowerBound: true,
		}
	}
	return SearchResultSet{Results: scan.results, Total: scan.total, Facets: scan.facets.groups()}
}

func textConditionScanBudget(ctx context.Context, now time.Time) time.Duration {
	deadline, hasDeadline := ctx.Deadline()
	if !hasDeadline {
		return completeDiskSearchMaximumDuration
	}
	remaining := deadline.Sub(now)
	return min(completeDiskSearchMaximumDuration, remaining-remaining/4)
}

type textConditionScan struct {
	results           []SearchResult
	facets            *facetCollector
	orphans           []string
	total             int
	partial           bool
	lookahead         bool
	countUnfinishable bool
	maximumResults    int
}

func (b *BleveDiskIndex) collectTextConditionPage(
	ctx context.Context,
	req SearchRequest,
	page *bleve.SearchResult,
	scan *textConditionScan,
) (bool, error) {
	var projections []searchHitProjection
	var present []bool
	if req.WithFacets && !scan.countUnfinishable {
		var err error
		projections, present, err = b.loadSearchHitProjections(ctx, page.Hits, req)
		if err != nil {
			return scan.pageError(ctx, fmt.Errorf("load search documents: %w", err))
		}
	}
	for position, hit := range page.Hits {
		if errors.Is(context.Cause(ctx), ErrCompleteSearchBudgetExceeded) {
			scan.partial = true
			return true, nil
		}
		var projection searchHitProjection
		var found bool
		if projections != nil {
			projection, found = projections[position], present[position]
		} else {
			var err error
			projection, found, err = b.loadSearchHitProjection(ctx, hit, req)
			if err != nil {
				return scan.pageError(ctx, fmt.Errorf("load search document: %w", err))
			}
		}
		if !found {
			scan.orphans = append(scan.orphans, hit.ID)
			continue
		}
		if !allowsDocument(projection.document, req) {
			continue
		}
		done, err := scan.collectProjection(ctx, req, hit, projection)
		if done || err != nil {
			return done, err
		}
	}

	return false, nil
}

func (scan *textConditionScan) collectProjection(
	ctx context.Context,
	req SearchRequest,
	hit *search.DocumentMatch,
	projection searchHitProjection,
) (bool, error) {
	scan.facets.observe(projection.document)
	scan.total++
	if scan.total > req.MaxResults && !req.WithFacets && hasRequiredTextConditions(req) {
		scan.lookahead = true
		return true, nil
	}
	if len(scan.results) >= req.MaxResults {
		return false, nil
	}
	mapped, err := projection.result(ctx, hit, req)
	if err != nil {
		return scan.pageError(ctx, err)
	}
	scan.results = append(scan.results, mapped)
	if scan.countUnfinishable && len(scan.results) == req.MaxResults {
		scan.lookahead = true
		return true, nil
	}
	return false, nil
}

func (scan *textConditionScan) pageError(ctx context.Context, err error) (bool, error) {
	if errors.Is(context.Cause(ctx), ErrCompleteSearchBudgetExceeded) {
		scan.partial = true
		return true, nil
	}

	return false, err
}

func (b *BleveDiskIndex) textConditionPage(
	ctx context.Context,
	req SearchRequest,
	pageSize int,
	searchAfter []string,
) (*bleve.SearchResult, error) {
	query := bleveSearchQuery(req, b.multilingual, b.analyzerScope)
	query = withBleveFilterCandidates(query, req)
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

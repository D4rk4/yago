package searchindex

import (
	"context"
	"errors"
	"fmt"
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
	scan, err := b.scanTextConditionSnapshots(searchContext, req, indexedDocuments, maximumHits)
	if err != nil {
		return SearchResultSet{}, nil, err
	}
	rescoreStoredQuotedPhrasePrefix(scan.results, req)
	rescoreStoredProximity(scan.results, req)
	return scan.result(req.MaxResults), scan.orphans, nil
}

func (b *BleveDiskIndex) scanTextConditionSnapshots(
	ctx context.Context,
	req SearchRequest,
	indexedDocuments int,
	maximumHits int,
) (textConditionScan, error) {
	first := newTextConditionScan(req, indexedDocuments)
	if indexedDocuments == 0 {
		return first, nil
	}
	page, err := b.textConditionPage(ctx, req, min(completeDiskSearchPageHits, maximumHits))
	if err != nil {
		readErr := first.readError(ctx, err)
		return first, readErr
	}
	complete := len(page.Hits) == bleveDocumentCount(page.Total)
	needTotal := complete || textConditionNeedsTotal(req, page.Total, maximumHits)
	if _, err := b.collectTextConditionPage(ctx, req, page, &first, needTotal); err != nil {
		return first, err
	}
	if first.endedEarly || complete {
		return first, nil
	}
	if !needTotal && len(first.results) == req.MaxResults {
		first.endedEarly = true
		return first, nil
	}
	size := maximumHits
	if page.Total > uint64(maximumHits) {
		size = min(maximumHits, completeDiskSearchBroadWindowHits)
	}
	return b.scanTextConditionSecondSnapshot(ctx, req, maximumHits, size, first)
}

func (b *BleveDiskIndex) scanTextConditionSecondSnapshot(
	ctx context.Context,
	req SearchRequest,
	maximumHits int,
	size int,
	first textConditionScan,
) (textConditionScan, error) {
	page, err := b.textConditionPage(ctx, req, size)
	if err != nil {
		readErr := first.readError(ctx, err)
		return first, readErr
	}
	second := newTextConditionScan(req, bleveDocumentCount(page.Total))
	complete := len(page.Hits) == bleveDocumentCount(page.Total)
	needTotal := textConditionNeedsTotal(req, page.Total, maximumHits)
	if _, err := b.collectTextConditionPage(ctx, req, page, &second, needTotal); err != nil {
		return second, err
	}
	if !complete {
		second.endedEarly = true
	}
	if second.endedEarly && len(first.results) > len(second.results) {
		first.endedEarly = true
		return first, nil
	}
	return second, nil
}

func textConditionNeedsTotal(req SearchRequest, matched uint64, maximumHits int) bool {
	return matched <= uint64(maximumHits) && (req.WithFacets || !hasRequiredTextConditions(req))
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
	results    []SearchResult
	facets     *facetCollector
	orphans    []string
	total      int
	endedEarly bool
}

func newTextConditionScan(req SearchRequest, indexedDocuments int) textConditionScan {
	return textConditionScan{
		results: make([]SearchResult, 0, min(req.MaxResults, indexedDocuments)),
		facets:  newFacetCollector(req.WithFacets),
	}
}

func (scan *textConditionScan) result(maximumResults int) SearchResultSet {
	if scan.endedEarly {
		return SearchResultSet{
			Results:         scan.results,
			Total:           len(scan.results),
			TotalLowerBound: true,
			Partial:         len(scan.results) < maximumResults,
		}
	}
	return SearchResultSet{Results: scan.results, Total: scan.total, Facets: scan.facets.groups()}
}

func (scan *textConditionScan) readError(ctx context.Context, err error) error {
	if errors.Is(context.Cause(ctx), ErrCompleteSearchBudgetExceeded) {
		scan.endedEarly = true
		return nil
	}
	return err
}

func (b *BleveDiskIndex) collectTextConditionPage(
	ctx context.Context,
	req SearchRequest,
	page *bleve.SearchResult,
	scan *textConditionScan,
	needTotal bool,
) (bool, error) {
	for start := 0; start < len(page.Hits); start += completeDiskSearchPageHits {
		if cause := context.Cause(ctx); cause != nil {
			return true, scan.readError(ctx, fmt.Errorf("examine search context: %w", cause))
		}
		end := min(start+completeDiskSearchPageHits, len(page.Hits))
		projections, present, err := b.textConditionPageProjections(ctx, req, page.Hits[start:end])
		if err != nil {
			return true, scan.readError(ctx, err)
		}
		for position := start; position < end; position++ {
			if cause := context.Cause(ctx); cause != nil {
				return true, scan.readError(ctx, fmt.Errorf("examine search context: %w", cause))
			}
			hit := page.Hits[position]
			var projection searchHitProjection
			var found bool
			if projections == nil {
				projection, found, err = b.textConditionProjection(ctx, req, hit)
				if err != nil {
					return true, scan.readError(ctx, err)
				}
			} else {
				projection, found = projections[position-start], present[position-start]
			}
			if err := scan.collectHit(ctx, req, hit, projection, found); err != nil {
				return true, scan.readError(ctx, err)
			}
			if !needTotal && len(scan.results) == req.MaxResults && position+1 < len(page.Hits) {
				scan.endedEarly = true
				return true, nil
			}
		}
	}
	return false, nil
}

func (b *BleveDiskIndex) textConditionProjection(
	ctx context.Context,
	req SearchRequest,
	hit *search.DocumentMatch,
) (searchHitProjection, bool, error) {
	projection, found, err := b.loadSearchHitProjection(ctx, hit, req)
	if err != nil {
		return searchHitProjection{}, false, fmt.Errorf("load search document: %w", err)
	}
	return projection, found, nil
}

func (scan *textConditionScan) collectHit(
	ctx context.Context,
	req SearchRequest,
	hit *search.DocumentMatch,
	projection searchHitProjection,
	found bool,
) error {
	if !found {
		scan.orphans = append(scan.orphans, hit.ID)
		return nil
	}
	if !allowsDocument(projection.document, req) {
		return nil
	}
	scan.facets.observe(projection.document)
	scan.total++
	if len(scan.results) >= req.MaxResults {
		return nil
	}
	mapped, err := projection.result(ctx, hit, req)
	if err != nil {
		return err
	}
	scan.results = append(scan.results, mapped)
	return nil
}

func (b *BleveDiskIndex) textConditionPage(
	ctx context.Context,
	req SearchRequest,
	pageSize int,
) (*bleve.SearchResult, error) {
	query := bleveSearchQuery(req, b.multilingual, b.analyzerScope)
	query = withBleveFilterCandidates(query, req)
	request := bleve.NewSearchRequest(withBleveSearchDeadline(req, query))
	request.Size = pageSize
	request.SortBy([]string{"-_score", "_id"})
	request.Explain = req.Explain || req.IncludeFieldScores
	request.Fields = storedSearchFields(req, b.storedCandidates)
	page, err := b.readSearchPage(bleveFieldScoreSearchContext(ctx, req), request)
	if err != nil {
		return nil, fmt.Errorf("search documents: %w", bleveSearchOperationError(ctx, err))
	}
	if err := bleveSearchCompletionError(ctx, page); err != nil {
		return nil, fmt.Errorf("search documents: %w", err)
	}
	if len(page.Hits) < min(pageSize, bleveDocumentCount(page.Total)) {
		return nil, fmt.Errorf("search documents: %w", errIncompleteBleveSearch)
	}
	return page, nil
}

package searchindex

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/search"
)

func (b *BleveDiskIndex) searchBoundedHits(
	ctx context.Context,
	req SearchRequest,
	indexedDocuments int,
) (SearchResultSet, []string, error) {
	return b.searchBoundedHitsWithin(
		ctx,
		req,
		indexedDocuments,
		completeDiskSearchMaximumHits,
	)
}

func (b *BleveDiskIndex) searchBoundedHitsWithin(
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
	page, err := b.textConditionPage(ctx, req, min(completeDiskSearchPageHits, maximumHits))
	if err != nil {
		readErr := first.readError(ctx, err)
		return first, readErr
	}
	first.aboveHitLimit = bleveDocumentCount(page.Total) > maximumHits
	complete := len(page.Hits) == bleveDocumentCount(page.Total)
	needTotal := complete || textConditionNeedsTotal(req, page.Total, maximumHits)
	if err := b.collectTextConditionPage(ctx, req, page, &first, needTotal); err != nil {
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
	if first.aboveHitLimit {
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
	release, err := admitBleveDiskSearch(ctx, b.largeSearchAdmission)
	if err != nil {
		readErr := first.readError(ctx, err)
		return first, readErr
	}
	defer release()
	page, err := b.textConditionPage(ctx, req, size)
	if err != nil {
		readErr := first.readError(ctx, err)
		return first, readErr
	}
	second := newTextConditionScan(req, bleveDocumentCount(page.Total))
	second.aboveHitLimit = len(page.Hits) < bleveDocumentCount(page.Total)
	needTotal := textConditionNeedsTotal(req, page.Total, maximumHits)
	if err := b.collectTextConditionPage(ctx, req, page, &second, needTotal); err != nil {
		return second, err
	}
	second.endedEarly = second.endedEarly || second.aboveHitLimit
	second.outOfTime = second.outOfTime && !first.aboveHitLimit
	if second.endedEarly && len(first.results) > len(second.results) {
		first.endedEarly = true
		first.outOfTime = second.outOfTime
		return first, nil
	}
	return second, nil
}

func textConditionNeedsTotal(req SearchRequest, matched uint64, maximumHits int) bool {
	return bleveDocumentCount(matched) <= maximumHits &&
		(req.WithFacets || !hasRequiredTextConditions(req))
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
	results       []SearchResult
	facets        *facetCollector
	orphans       []string
	total         int
	aboveHitLimit bool
	endedEarly    bool
	outOfTime     bool
}

func newTextConditionScan(req SearchRequest, indexedDocuments int) textConditionScan {
	return textConditionScan{
		results: make([]SearchResult, 0, min(req.MaxResults, indexedDocuments)),
		facets:  newFacetCollector(req.WithFacets),
	}
}

func (scan *textConditionScan) result(maximumResults int) SearchResultSet {
	if scan.endedEarly {
		partial := len(scan.results) < maximumResults
		return SearchResultSet{
			Results:         scan.results,
			Total:           len(scan.results),
			TotalLowerBound: true,
			Partial:         partial,
			OutOfTime:       partial && scan.outOfTime,
		}
	}
	return SearchResultSet{Results: scan.results, Total: scan.total, Facets: scan.facets.groups()}
}

func (scan *textConditionScan) readError(ctx context.Context, err error) error {
	if errors.Is(context.Cause(ctx), ErrCompleteSearchBudgetExceeded) &&
		(errors.Is(err, ErrCompleteSearchBudgetExceeded) || errors.Is(err, ctx.Err())) {
		scan.endedEarly = true
		scan.outOfTime = !scan.aboveHitLimit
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
) error {
	for start := 0; start < len(page.Hits); start += completeDiskSearchPageHits {
		if cause := context.Cause(ctx); cause != nil {
			return scan.readError(ctx, fmt.Errorf("examine search context: %w", cause))
		}
		if err := b.collectTextConditionGroup(
			ctx,
			req,
			page.Hits[start:],
			scan,
			needTotal,
		); err != nil {
			return scan.readError(ctx, err)
		}
		if scan.endedEarly {
			return nil
		}
	}
	return nil
}

func (b *BleveDiskIndex) collectTextConditionGroup(
	ctx context.Context,
	req SearchRequest,
	remaining []*search.DocumentMatch,
	scan *textConditionScan,
	needTotal bool,
) error {
	hits := remaining[:min(completeDiskSearchPageHits, len(remaining))]
	projections, present, err := b.textConditionPageProjections(ctx, req, hits)
	if err != nil {
		return err
	}
	for position, hit := range hits {
		if cause := context.Cause(ctx); cause != nil {
			return fmt.Errorf("examine search context: %w", cause)
		}
		var projection searchHitProjection
		var found bool
		if projections == nil {
			projection, found, err = b.loadSearchHitProjection(ctx, hit, req)
			if err != nil {
				return fmt.Errorf("load search document: %w", err)
			}
		} else {
			projection, found = projections[position], present[position]
		}
		if err := scan.collectHit(ctx, req, hit, projection, found); err != nil {
			return err
		}
		if scan.stopsAtRowWindow(req, needTotal, position+1 < len(remaining)) {
			return nil
		}
	}
	return nil
}

func (scan *textConditionScan) stopsAtRowWindow(
	req SearchRequest,
	needTotal bool,
	moreHits bool,
) bool {
	if needTotal || len(scan.results) != req.MaxResults || !moreHits {
		return false
	}
	scan.endedEarly = true
	return true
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

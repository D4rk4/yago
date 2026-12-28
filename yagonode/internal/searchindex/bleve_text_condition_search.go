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
	if err := b.scanTextConditionPages(
		searchContext,
		req,
		indexedDocuments,
		maximumHits,
		&scan,
	); err != nil {
		return SearchResultSet{}, nil, err
	}
	if scan.separateCount && !scan.partial {
		scan.rowScanComplete = true
		if err := b.countTextConditionMatches(searchContext, req, maximumHits, &scan); err != nil {
			return SearchResultSet{}, nil, err
		}
	}
	rescoreStoredQuotedPhrasePrefix(scan.results, req)
	rescoreStoredProximity(scan.results, req)
	return scan.result(), scan.orphans, nil
}

func (b *BleveDiskIndex) scanTextConditionPages(
	ctx context.Context,
	req SearchRequest,
	matched, maximumHits int,
	scan *textConditionScan,
) error {
	version := b.ChangeVersion()
	var searchAfter []string
	for offset := 0; matched > 0; {
		if offset >= maximumHits {
			scan.partial = true
			break
		}
		pageSize := min(completeDiskSearchPageHits, maximumHits-offset)
		page, err := b.textConditionPage(ctx, req, pageSize, searchAfter)
		if err != nil {
			_, pageErr := scan.pageError(ctx, err)
			return pageErr
		}
		pageTotal := bleveDocumentCount(page.Total)
		if offset == 0 {
			scan.configureFirstPage(req, pageTotal, len(page.Hits), maximumHits)
		}
		complete, err := textConditionPageProgress(offset, pageTotal, len(page.Hits), pageSize)
		if err != nil {
			return err
		}
		done, err := b.collectTextConditionPage(ctx, req, page, scan)
		if err != nil || done {
			return err
		}
		if complete {
			scan.rowPartial = b.textConditionRowsPartial(scan, offset, version)
			break
		}
		offset += len(page.Hits)
		last := page.Hits[len(page.Hits)-1]
		searchAfter = []string{strconv.FormatFloat(last.Score, 'g', -1, 64), last.ID}
	}
	return nil
}

func (b *BleveDiskIndex) textConditionRowsPartial(
	scan *textConditionScan,
	offset int,
	version uint64,
) bool {
	return offset > 0 && len(scan.results) < scan.maximumResults &&
		(version%2 != 0 || version != b.ChangeVersion())
}

func (scan *textConditionScan) configureFirstPage(
	req SearchRequest,
	matched, pageHits, maximumHits int,
) {
	scan.countUnfinishable = matched > maximumHits
	scan.separateCount = !scan.countUnfinishable && matched > pageHits &&
		(req.WithFacets || !hasRequiredTextConditions(req))
	scan.rowWindowOnly = scan.countUnfinishable || scan.separateCount
	scan.uniqueRows = matched > pageHits
}

func (scan *textConditionScan) result() SearchResultSet {
	if scan.partial {
		return SearchResultSet{
			Results:         scan.results,
			Total:           len(scan.results),
			TotalLowerBound: true,
			Partial: scan.rowPartial ||
				!scan.rowScanComplete && len(scan.results) < scan.maximumResults,
		}
	}
	if scan.rowPartial && !scan.separateCount {
		return SearchResultSet{
			Results:         scan.results,
			Total:           len(scan.results),
			TotalLowerBound: true,
			Partial:         true,
		}
	}
	if scan.lookahead {
		return SearchResultSet{
			Results:         scan.results,
			Total:           len(scan.results),
			TotalLowerBound: true,
		}
	}
	return SearchResultSet{
		Results: scan.results,
		Total:   scan.total,
		Facets:  scan.facets.groups(),
		Partial: scan.rowPartial,
	}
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
	seen              map[string]bool
	total             int
	partial           bool
	rowPartial        bool
	lookahead         bool
	countUnfinishable bool
	separateCount     bool
	rowWindowOnly     bool
	rowScanComplete   bool
	uniqueRows        bool
	maximumResults    int
}

func (b *BleveDiskIndex) collectTextConditionPage(
	ctx context.Context,
	req SearchRequest,
	page *bleve.SearchResult,
	scan *textConditionScan,
) (bool, error) {
	projections, present, err := b.textConditionPageProjections(ctx, req, page.Hits, scan)
	if err != nil {
		return scan.pageError(ctx, err)
	}
	for position, hit := range page.Hits {
		if errors.Is(context.Cause(ctx), ErrCompleteSearchBudgetExceeded) {
			scan.partial = true
			return true, nil
		}
		if scan.alreadySeen(hit.ID) {
			continue
		}
		projection, found, err := b.textConditionProjection(
			ctx, req, hit, position, projections, present,
		)
		if err != nil {
			return scan.pageError(ctx, err)
		}
		done, err := scan.collectHit(ctx, req, hit, projection, found)
		if done || err != nil {
			return done, err
		}
	}

	return false, nil
}

func (b *BleveDiskIndex) textConditionPageProjections(
	ctx context.Context,
	req SearchRequest,
	hits []*search.DocumentMatch,
	scan *textConditionScan,
) ([]searchHitProjection, []bool, error) {
	if !req.WithFacets || scan.rowWindowOnly {
		return nil, nil, nil
	}
	projections, present, err := b.loadSearchHitProjections(ctx, hits, req)
	if err != nil {
		return nil, nil, fmt.Errorf("load search documents: %w", err)
	}
	return projections, present, nil
}

func (b *BleveDiskIndex) textConditionProjection(
	ctx context.Context,
	req SearchRequest,
	hit *search.DocumentMatch,
	position int,
	projections []searchHitProjection,
	present []bool,
) (searchHitProjection, bool, error) {
	if projections != nil {
		return projections[position], present[position], nil
	}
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
) (bool, error) {
	if !found {
		scan.orphans = append(scan.orphans, hit.ID)
		return false, nil
	}
	if !allowsDocument(projection.document, req) {
		return false, nil
	}
	return scan.collectProjection(ctx, req, hit, projection)
}

func (scan *textConditionScan) alreadySeen(id string) bool {
	if !scan.uniqueRows {
		return false
	}
	if scan.seen[id] {
		return true
	}
	if scan.seen == nil {
		scan.seen = make(map[string]bool)
	}
	scan.seen[id] = true
	return false
}

func (scan *textConditionScan) collectProjection(
	ctx context.Context,
	req SearchRequest,
	hit *search.DocumentMatch,
	projection searchHitProjection,
) (bool, error) {
	if !scan.rowWindowOnly {
		scan.facets.observe(projection.document)
	}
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
	if scan.rowWindowOnly && len(scan.results) == req.MaxResults {
		scan.lookahead = scan.countUnfinishable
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

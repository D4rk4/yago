package searchindex

import (
	"context"
	"fmt"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/search"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func (b *BleveDiskIndex) countTextConditionMatches(
	ctx context.Context,
	req SearchRequest,
	maximumHits int,
	scan *textConditionScan,
) error {
	var after []string
	total := 0
	scan.facets = newFacetCollector(req.WithFacets)
	for offset := 0; ; {
		if offset >= maximumHits {
			scan.partial = true
			return nil
		}
		pageSize := min(completeDiskSearchPageHits, maximumHits-offset)
		page, err := b.textConditionCountPage(ctx, req, pageSize, after)
		if err != nil {
			_, pageErr := scan.pageError(ctx, err)
			return pageErr
		}
		matched := bleveDocumentCount(page.Total)
		if matched > maximumHits {
			scan.partial = true
			return nil
		}
		complete, err := textConditionPageProgress(offset, matched, len(page.Hits), pageSize)
		if err != nil {
			return err
		}
		if len(page.Hits) == 0 {
			break
		}
		accepted, err := b.countTextConditionPage(ctx, req, page.Hits, scan)
		if err != nil {
			_, pageErr := scan.pageError(ctx, err)
			return pageErr
		}
		total += accepted
		offset += len(page.Hits)
		if complete {
			break
		}
		after = []string{page.Hits[len(page.Hits)-1].ID}
	}
	scan.total = total
	return nil
}

func (b *BleveDiskIndex) countTextConditionPage(
	ctx context.Context,
	req SearchRequest,
	hits []*search.DocumentMatch,
	scan *textConditionScan,
) (int, error) {
	projections, present, err := b.loadTextConditionCountProjections(ctx, hits, req)
	if err != nil {
		return 0, fmt.Errorf("load search documents: %w", err)
	}
	return scan.countProjections(ctx, req, hits, projections, present)
}

func textConditionPageProgress(offset, matched, hits, pageSize int) (bool, error) {
	if offset == 0 {
		if err := completeSearchPageProgress(offset, matched, hits, pageSize); err != nil {
			return false, err
		}
		return hits >= matched, nil
	}
	return hits < pageSize, nil
}

func (scan *textConditionScan) countProjections(
	ctx context.Context,
	req SearchRequest,
	hits []*search.DocumentMatch,
	projections []searchHitProjection,
	present []bool,
) (int, error) {
	total := 0
	for position, hit := range hits {
		if err := ctx.Err(); err != nil {
			return total, fmt.Errorf("count search context: %w", err)
		}
		if !present[position] {
			scan.orphans = append(scan.orphans, hit.ID)
			continue
		}
		if allowsDocument(projections[position].document, req) {
			total++
			scan.facets.observe(projections[position].document)
		}
	}
	return total, nil
}

func (b *BleveDiskIndex) loadTextConditionCountProjections(
	ctx context.Context,
	hits []*search.DocumentMatch,
	req SearchRequest,
) ([]searchHitProjection, []bool, error) {
	directory, supported := b.documents.(documentstore.DocumentSetDirectory)
	if req.CandidateOnly || !supported {
		return b.loadSearchHitProjections(ctx, hits, req)
	}
	ids := make([]string, len(hits))
	for position, hit := range hits {
		ids[position] = hit.ID
	}
	documents, present, err := directory.Documents(ctx, ids)
	if err != nil {
		return nil, nil, fmt.Errorf("load stored documents: %w", err)
	}
	if len(documents) != len(ids) || len(present) != len(ids) {
		return nil, nil, fmt.Errorf(
			"document set results = %d/%d, want %d",
			len(documents),
			len(present),
			len(ids),
		)
	}
	projections := make([]searchHitProjection, len(documents))
	for position, document := range documents {
		projections[position] = searchHitProjection{document: document}
	}
	return projections, present, nil
}

func (b *BleveDiskIndex) textConditionCountPage(
	ctx context.Context,
	req SearchRequest,
	pageSize int,
	after []string,
) (*bleve.SearchResult, error) {
	query := bleveSearchQuery(req, b.multilingual, b.analyzerScope)
	query = withBleveFilterCandidates(query, req)
	request := bleve.NewSearchRequest(withBleveSearchDeadline(req, query))
	request.Size = pageSize
	request.Score = bleve.ScoreNone
	request.SortBy([]string{"_id"})
	request.SetSearchAfter(after)
	request.Fields = storedSearchFields(req, b.storedCandidates)
	page, err := b.readSearchPage(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("search documents: %w", bleveSearchOperationError(ctx, err))
	}
	if err := bleveSearchCompletionError(ctx, page); err != nil {
		return nil, fmt.Errorf("search documents: %w", err)
	}
	return page, nil
}

package searchindex

import (
	"context"
	"fmt"

	"github.com/blevesearch/bleve/v2/search"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func (b *BleveDiskIndex) textConditionPageProjections(
	ctx context.Context,
	req SearchRequest,
	hits []*search.DocumentMatch,
) ([]searchHitProjection, []bool, error) {
	if b.supportsSearchHitProjectionSet(req) {
		return b.loadSearchHitProjections(ctx, hits, req)
	}
	directory, supported := b.documents.(documentstore.DocumentSetDirectory)
	if !supported {
		return nil, nil, nil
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
			len(documents), len(present), len(ids),
		)
	}
	projections := make([]searchHitProjection, len(documents))
	for position, document := range documents {
		projections[position] = searchHitProjection{document: document}
	}
	return projections, present, nil
}

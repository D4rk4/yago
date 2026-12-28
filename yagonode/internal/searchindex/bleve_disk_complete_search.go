package searchindex

import (
	"context"
	"errors"
	"time"
)

const (
	completeDiskSearchMaximumDuration = 5 * time.Second
	completeDiskSearchMaximumHits     = 100_000
	completeDiskSearchBroadWindowHits = 16_384
	completeDiskSearchPageHits        = 256
)

var ErrCompleteSearchBudgetExceeded = errors.New("complete search scan budget exceeded")

func (b *BleveDiskIndex) searchCompleteHits(
	ctx context.Context,
	req SearchRequest,
	indexedDocuments int,
) (SearchResultSet, []string, error) {
	return b.searchCompleteHitsWithin(
		ctx, req, indexedDocuments, completeDiskSearchMaximumHits,
	)
}

func (b *BleveDiskIndex) searchCompleteHitsWithin(
	ctx context.Context,
	req SearchRequest,
	indexedDocuments int,
	maximumHits int,
) (SearchResultSet, []string, error) {
	return b.searchTextConditionHitsWithin(ctx, req, indexedDocuments, maximumHits)
}

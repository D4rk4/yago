package searchindex

import (
	"context"
	"errors"
	"time"
)

const (
	completeDiskSearchMaximumDuration = 5 * time.Second
	completeDiskSearchMaximumHits     = 100_000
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

func completeSearchPageProgress(
	offset int,
	matchedDocuments int,
	hits int,
	pageSize int,
) error {
	remaining := matchedDocuments - offset
	if remaining > 0 && (hits == 0 || hits < min(pageSize, remaining)) {
		return errIncompleteBleveSearch
	}

	return nil
}

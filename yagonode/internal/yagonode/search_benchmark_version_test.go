package yagonode

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
)

type benchmarkIndex struct {
	*searchindex.CachedSearchIndex
	partial atomic.Bool
	failed  atomic.Bool
}

func (index *benchmarkIndex) Search(
	ctx context.Context,
	request searchindex.SearchRequest,
) (searchindex.SearchResultSet, error) {
	result, err := index.CachedSearchIndex.Search(ctx, request)
	if result.Partial {
		index.partial.Store(true)
	}
	if err != nil {
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) &&
			!errors.Is(err, searchindex.ErrCompleteSearchBudgetExceeded) {
			index.failed.Store(true)
		}
		return result, fmt.Errorf("search benchmark index: %w", err)
	}
	return result, nil
}

func (index *benchmarkIndex) SearchEvidence(
	ctx context.Context, request searchindex.SearchRequest, results []searchindex.SearchResult,
) ([]searchindex.SearchResult, error) {
	enriched, err := index.CachedSearchIndex.SearchEvidence(ctx, request, results)
	if err != nil {
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) &&
			!errors.Is(err, searchindex.ErrCompleteSearchBudgetExceeded) {
			index.failed.Store(true)
		}
		return nil, fmt.Errorf("search benchmark evidence: %w", err)
	}
	return enriched, nil
}

func benchmarkLowerBound(response searchcore.Response) bool {
	return response.Availability.TotalLowerBound
}

func benchmarkPartialAvailable() bool    { return true }
func benchmarkLowerBoundAvailable() bool { return true }

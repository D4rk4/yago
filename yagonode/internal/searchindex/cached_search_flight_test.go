package searchindex

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type gatedSearchIndex struct {
	countingIndex
	calls     atomic.Int32
	gate      chan struct{}
	firstFail error
}

func (index *gatedSearchIndex) Search(
	_ context.Context,
	_ SearchRequest,
) (SearchResultSet, error) {
	call := index.calls.Add(1)
	if call == 1 {
		<-index.gate
		if index.firstFail != nil {
			return SearchResultSet{}, index.firstFail
		}
	}

	return SearchResultSet{
		Results: []SearchResult{{URL: "https://example.org/shared"}},
		Total:   1,
	}, nil
}

func TestCachedSearchIndexSharesOneSearchAcrossIdenticalMisses(t *testing.T) {
	inner := &gatedSearchIndex{gate: make(chan struct{})}
	cache := NewCachedSearchIndex(inner, 4)
	answers := concurrentCachedSearches(t, cache, inner, 4)
	if inner.calls.Load() != 1 {
		t.Fatalf("inner searches = %d, want 1", inner.calls.Load())
	}
	answers[0].Results[0].URL = "https://example.org/changed"
	for index, answer := range answers[1:] {
		if answer.err != nil || answer.Results[0].URL != "https://example.org/shared" {
			t.Fatalf("follower %d answer = %+v", index, answer)
		}
	}
}

func TestCachedSearchIndexFollowersSearchAloneAfterLeaderFailure(t *testing.T) {
	inner := &gatedSearchIndex{gate: make(chan struct{}), firstFail: errors.New("leader failed")}
	cache := NewCachedSearchIndex(inner, 4)
	answers := concurrentCachedSearches(t, cache, inner, 3)
	if !errors.Is(answers[0].err, inner.firstFail) {
		t.Fatalf("leader error = %v, want leader failure", answers[0].err)
	}
	for index, answer := range answers[1:] {
		if answer.err != nil || len(answer.Results) != 1 {
			t.Fatalf("follower %d answer = %+v", index, answer)
		}
	}
	if inner.calls.Load() != 3 {
		t.Fatalf("inner searches = %d, want 3", inner.calls.Load())
	}
}

func TestCachedSearchIndexFollowerStopsAtItsDeadline(t *testing.T) {
	inner := &gatedSearchIndex{gate: make(chan struct{})}
	cache := NewCachedSearchIndex(inner, 4)
	leader := make(chan error, 1)
	go func() {
		_, err := cache.Search(context.Background(), cachedRequest())
		leader <- err
	}()
	waitForFlightFollowers(t, cache, 0)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cache.Search(ctx, cachedRequest()); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled follower error = %v", err)
	}
	close(inner.gate)
	if err := <-leader; err != nil {
		t.Fatalf("leader error = %v", err)
	}
	if inner.calls.Load() != 1 {
		t.Fatalf("inner searches = %d, want 1", inner.calls.Load())
	}
}

func TestCachedSearchIndexDoesNotJoinFlightFromEarlierGeneration(t *testing.T) {
	inner := &gatedSearchIndex{gate: make(chan struct{})}
	cache := NewCachedSearchIndex(inner, 4)
	leader := make(chan error, 1)
	go func() {
		_, err := cache.Search(context.Background(), cachedRequest())
		leader <- err
	}()
	waitForFlightFollowers(t, cache, 0)
	cache.invalidate()
	if _, err := cache.Search(context.Background(), cachedRequest()); err != nil {
		t.Fatalf("new generation search: %v", err)
	}
	close(inner.gate)
	if err := <-leader; err != nil {
		t.Fatalf("leader error = %v", err)
	}
	if inner.calls.Load() != 2 {
		t.Fatalf("inner searches = %d, want 2", inner.calls.Load())
	}
}

type cachedSearchAnswer struct {
	SearchResultSet
	err error
}

func concurrentCachedSearches(
	t *testing.T,
	cache *CachedSearchIndex,
	inner *gatedSearchIndex,
	callers int,
) []cachedSearchAnswer {
	t.Helper()
	answers := make([]cachedSearchAnswer, callers)
	var searches sync.WaitGroup
	for caller := range callers {
		searches.Go(func() {
			results, err := cache.Search(context.Background(), cachedRequest())
			answers[caller] = cachedSearchAnswer{SearchResultSet: results, err: err}
		})
		waitForFlightFollowers(t, cache, caller)
	}
	close(inner.gate)
	searches.Wait()

	return answers
}

func waitForFlightFollowers(t *testing.T, cache *CachedSearchIndex, followers int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cache.mu.Lock()
		joined := -1
		for _, flight := range cache.flights {
			joined = flight.followers
		}
		cache.mu.Unlock()
		if joined == followers {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("search flight did not reach %d followers", followers)
}

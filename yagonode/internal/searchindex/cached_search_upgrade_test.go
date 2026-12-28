package searchindex

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

type observedUpgradeSearchIndex struct {
	*BleveDiskIndex
	searches atomic.Int32
	started  chan struct{}
	resume   chan struct{}
}

func (index *observedUpgradeSearchIndex) Search(
	ctx context.Context,
	request SearchRequest,
) (SearchResultSet, error) {
	call := index.searches.Add(1)
	result, err := index.BleveDiskIndex.Search(ctx, request)
	if call == 1 && index.started != nil {
		close(index.started)
		<-index.resume
	}
	return result, err
}

func cachedUpgradeFixture(t *testing.T, shards int) (*observedUpgradeSearchIndex, SearchRequest) {
	t.Helper()
	current := documentstore.Document{
		NormalizedURL: "https://cache-test.invalid/page",
		Title:         "amber lantern",
		Language:      "en",
		FirstSeenAt:   time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	legacy := current
	legacy.FirstSeenAt = time.Time{}
	index := newFilterUpgradeShardedFixture(t, []documentstore.Document{legacy}, shards)
	index.documents.(*fakeDocumentDirectory).documents[documentID(current)] = current
	request := SearchRequest{
		Query:         "amber lantern",
		MaxResults:    10,
		MinFirstSeen:  current.FirstSeenAt,
		CandidateOnly: true,
	}
	return &observedUpgradeSearchIndex{BleveDiskIndex: index}, request
}

func upgradeCachedFixture(t *testing.T, index *BleveDiskIndex) {
	t.Helper()
	written, err := index.upgradeBleveFilters(t.Context(), nil, time.Millisecond)
	if err != nil || written != 1 {
		t.Fatalf("upgrade written=%d error=%v", written, err)
	}
}

func TestCachedSearchUpgradeInvalidatesChangedProjection(t *testing.T) {
	index, request := cachedUpgradeFixture(t, diskShardCount)
	cache := NewCachedSearchIndex(index, 4)
	for range 2 {
		result, err := cache.Search(t.Context(), request)
		if err != nil || result.Total != 0 || result.Partial || result.TotalLowerBound {
			t.Fatalf("legacy result=%+v error=%v", result, err)
		}
	}
	if index.searches.Load() != 1 {
		t.Fatalf("legacy searches=%d, want 1", index.searches.Load())
	}
	upgradeCachedFixture(t, index.BleveDiskIndex)
	result, err := cache.Search(t.Context(), request)
	if err != nil || result.Total != 1 || len(result.Results) != 1 || result.Partial {
		t.Fatalf("upgraded result=%+v error=%v", result, err)
	}
	entry := cache.entries[cacheKey(request)]
	version := index.ChangeVersion()
	complete, err := index.bleveFilterUpgradeComplete(t.Context())
	if err != nil || !complete {
		t.Fatalf("upgrade check complete=%t error=%v", complete, err)
	}
	written, err := index.upgradeBleveFilters(t.Context(), nil, time.Millisecond)
	if err != nil || written != 0 || index.ChangeVersion() != version {
		t.Fatalf(
			"unchanged upgrade written=%d version=%d error=%v",
			written,
			index.ChangeVersion(),
			err,
		)
	}
	result, err = cache.Search(t.Context(), request)
	if err != nil || result.Total != 1 || cache.entries[cacheKey(request)] != entry ||
		index.searches.Load() != 2 {
		t.Fatalf("unchanged result=%+v searches=%d error=%v", result, index.searches.Load(), err)
	}
}

func TestCachedSearchUpgradeRejectsInFlightEntry(t *testing.T) {
	index, request := cachedUpgradeFixture(t, 1)
	index.started, index.resume = make(chan struct{}), make(chan struct{})
	cache := NewCachedSearchIndex(index, 4)
	answer := make(chan cachedSearchAnswer, 1)
	go func() {
		result, err := cache.Search(context.Background(), request)
		answer <- cachedSearchAnswer{SearchResultSet: result, err: err}
	}()
	<-index.started
	upgradeCachedFixture(t, index.BleveDiskIndex)
	close(index.resume)
	first := <-answer
	if first.err != nil || first.Total != 0 || len(cache.entries) != 0 {
		t.Fatalf("in-flight result=%+v entries=%d", first, len(cache.entries))
	}
	result, err := cache.Search(t.Context(), request)
	if err != nil || result.Total != 1 || index.searches.Load() != 2 {
		t.Fatalf("new result=%+v searches=%d error=%v", result, index.searches.Load(), err)
	}
}

func TestCachedSearchUpgradeSeparatesInFlightGenerations(t *testing.T) {
	index, request := cachedUpgradeFixture(t, 1)
	index.started, index.resume = make(chan struct{}), make(chan struct{})
	cache := NewCachedSearchIndex(index, 4)
	answer := make(chan cachedSearchAnswer, 1)
	go func() {
		result, err := cache.Search(context.Background(), request)
		answer <- cachedSearchAnswer{SearchResultSet: result, err: err}
	}()
	<-index.started
	upgradeCachedFixture(t, index.BleveDiskIndex)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	result, err := cache.Search(ctx, request)
	cancel()
	close(index.resume)
	first := <-answer
	if err != nil || result.Total != 1 || first.err != nil || first.Total != 0 {
		t.Fatalf("new result=%+v error=%v, old result=%+v", result, err, first)
	}
	result, err = cache.Search(t.Context(), request)
	if err != nil || result.Total != 1 || index.searches.Load() != 2 {
		t.Fatalf("stored result=%+v searches=%d error=%v", result, index.searches.Load(), err)
	}
}

func TestCachedSearchRejectsInFlightEntryAfterWrapperWrite(t *testing.T) {
	added := batchDoc("https://cache-test.invalid/added", "amber lantern")
	for name, write := range map[string]func(*CachedSearchIndex) error{
		"index":  func(cache *CachedSearchIndex) error { return cache.Index(t.Context(), added) },
		"delete": func(cache *CachedSearchIndex) error { return cache.Delete(t.Context(), documentID(added)) },
	} {
		t.Run(name, func(t *testing.T) {
			index, request := cachedUpgradeFixture(t, 1)
			index.documents.(*fakeDocumentDirectory).documents[documentID(added)] = added
			request.MinFirstSeen = time.Time{}
			want := 2
			if name == "delete" {
				want = 1
				if err := index.Index(t.Context(), added); err != nil {
					t.Fatal(err)
				}
			}
			index.started, index.resume = make(chan struct{}), make(chan struct{})
			cache := NewCachedSearchIndex(index, 4)
			answer := make(chan cachedSearchAnswer, 1)
			go func() {
				result, err := cache.Search(context.Background(), request)
				answer <- cachedSearchAnswer{SearchResultSet: result, err: err}
			}()
			<-index.started
			err := write(cache)
			close(index.resume)
			first := <-answer
			if err != nil || first.err != nil || first.Total != 3-want {
				t.Fatalf("write error=%v, in-flight result=%+v", err, first)
			}
			result, err := cache.Search(t.Context(), request)
			if err != nil || result.Total != want || index.searches.Load() != 2 {
				t.Fatalf("new result=%+v searches=%d error=%v", result, index.searches.Load(), err)
			}
		})
	}
}

func TestCachedSearchUpgradeAfterWrapperWriteInvalidatesEntry(t *testing.T) {
	index, request := cachedUpgradeFixture(t, 1)
	cache := NewCachedSearchIndex(index, 4)
	document := batchDoc("https://cache-test.invalid/other", "other content")
	if err := cache.Index(t.Context(), document); err != nil {
		t.Fatal(err)
	}
	before, err := cache.Search(t.Context(), request)
	if err != nil || before.Total != 0 {
		t.Fatalf("before upgrade result=%+v error=%v", before, err)
	}
	upgradeCachedFixture(t, index.BleveDiskIndex)
	after, err := cache.Search(t.Context(), request)
	if err != nil || after.Total != 1 || index.searches.Load() != 2 {
		t.Fatalf("after upgrade result=%+v searches=%d error=%v", after, index.searches.Load(), err)
	}
}

func TestCachedSearchUnversionedIndexKeepsExistingInvalidation(t *testing.T) {
	index := &countingIndex{results: SearchResultSet{Total: 1}}
	cache := NewCachedSearchIndex(index, 4)
	first, err := cache.Search(t.Context(), cachedRequest())
	if err != nil || first.Total != 1 {
		t.Fatalf("first result=%+v error=%v", first, err)
	}
	index.results.Total = 2
	cached, err := cache.Search(t.Context(), cachedRequest())
	if err != nil || cached.Total != 1 || index.searches != 1 {
		t.Fatalf("cached result=%+v searches=%d error=%v", cached, index.searches, err)
	}
	if err := cache.Index(
		t.Context(),
		documentstore.Document{NormalizedURL: "https://cache-test.invalid/new"},
	); err != nil {
		t.Fatal(err)
	}
	updated, err := cache.Search(t.Context(), cachedRequest())
	if err != nil || updated.Total != 2 || index.searches != 2 {
		t.Fatalf("updated result=%+v searches=%d error=%v", updated, index.searches, err)
	}
}

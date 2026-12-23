package websearch

import (
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func TestQueryCacheKeepsAdultContentFilteredMark(t *testing.T) {
	cache := newQueryCache(time.Minute, 8, defaultCacheBytes, fixedClock())
	cache.put("q", []Result{
		{URL: "https://filtered.example/", AdultContentFiltered: true},
		{URL: "https://unrated.example/"},
	})

	got, ok := cache.get("q")
	if !ok || len(got) != 2 {
		t.Fatalf("get = %#v, %v", got, ok)
	}
	if !got[0].AdultContentFiltered {
		t.Fatalf("filtered row lost its mark: %#v", got[0])
	}
	if got[1].AdultContentFiltered {
		t.Fatalf("unrated row gained a mark: %#v", got[1])
	}
}

func TestCachedWebAnswerKeepsFreshSafetyRating(t *testing.T) {
	for _, testCase := range []struct {
		name       string
		safeSearch bool
		rating     searchcore.SafetyRating
	}{
		{name: "safe search on", safeSearch: true, rating: searchcore.SafetyProviderFiltered},
		{name: "safe search off", safeSearch: false, rating: searchcore.SafetyUnknown},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			fresh, cached, providerRequests := repeatedWebAnswers(t, testCase.safeSearch)
			if providerRequests != 1 {
				t.Fatalf("provider requests = %d, want 1", providerRequests)
			}
			if len(fresh) != 1 || fresh[0].SafetyRating != testCase.rating {
				t.Fatalf("fresh results = %#v", fresh)
			}
			if len(cached) != 1 || cached[0].SafetyRating != testCase.rating {
				t.Fatalf("cached results = %#v", cached)
			}
		})
	}
}

func repeatedWebAnswers(t *testing.T, safeSearch bool) (
	[]searchcore.Result,
	[]searchcore.Result,
	int32,
) {
	t.Helper()
	var providerRequests atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (
		*http.Response,
		error,
	) {
		providerRequests.Add(1)

		return htmlResponse(http.StatusOK, safeSearchDDGFixture), nil
	})}
	provider := NewDDGSProvider(DDGSConfig{
		Client: client, Backend: backendDuckDuckGo, SafeSearch: "off",
		CacheTTL: time.Minute, Now: fixedClock(),
	})
	primary := &stubSearcher{resp: searchcore.Response{
		Availability: searchcore.ResultAvailability{Exhausted: true},
	}}
	searcher := searchcore.NewSafeSearchSearcher(
		NewParallelSearcher(primary, provider, enabled),
	)
	request := searchcore.Request{
		Query: "RFC 9562", Limit: 5, Verify: searchcore.VerifyFalse,
		SafeSearch: safeSearch,
	}
	fresh, err := searcher.Search(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	cached, err := searcher.Search(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}

	return fresh.Results, cached.Results, providerRequests.Load()
}

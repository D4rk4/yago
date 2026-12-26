package searchremote

import (
	"context"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagoproto"
)

func cachingSearcher(t *testing.T, peer http.Handler) searcher {
	t.Helper()
	config := onePeerConfig(t, peer)
	config.CacheFirstRounds = true

	return NewSearcher(config).(searcher)
}

func searchedURLs(
	ctx context.Context,
	t *testing.T,
	swarm searcher,
	req searchcore.Request,
) []string {
	t.Helper()
	response, err := swarm.Search(ctx, req)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	urls := make([]string, 0, len(response.Results))
	for _, result := range response.Results {
		urls = append(urls, result.URL)
	}
	slices.Sort(urls)

	return urls
}

func TestRepeatedQuerySkipsTheCompletedRounds(t *testing.T) {
	peer := &twoRoundPeer{
		t: t, rows: numberedHashes("row", 2), joined: numberedHashes("join", 3),
	}
	swarm := cachingSearcher(t, peer)
	first := searchedURLs(t.Context(), t, swarm, twoWordRequest())
	second := searchedURLs(t.Context(), t, swarm, twoWordRequest())
	if len(first) != 5 || !slices.Equal(first, second) {
		t.Fatalf("first = %v, second = %v", first, second)
	}
	if asked := peer.requests(); len(asked) != 2 {
		t.Fatalf("requests = %d", len(asked))
	}
}

func TestRepeatedQueryKeepsTheOriginalWordPositions(t *testing.T) {
	swarm := cachingSearcher(t, &evidencePeer{t: t, ordinals: []int{0}})
	for search := range 3 {
		response, err := swarm.Search(t.Context(), searchcore.Request{
			Terms: []string{"how", "zephyr"}, Source: searchcore.SourceGlobal, Limit: 10,
		})
		if err != nil || len(response.Results) != 1 ||
			!slices.Equal(response.Results[0].EvidenceRequirementOrdinals, []int{1}) {
			t.Fatalf("search %d: response = %+v, err = %v", search, response, err)
		}
	}
}

func TestRepeatedQuerySendsOnlyTheIncompleteSecondRound(t *testing.T) {
	peer := &twoRoundPeer{
		t: t, rows: numberedHashes("row", 2), joined: numberedHashes("join", 3),
		secondRoundFailures: 1,
	}
	swarm := cachingSearcher(t, peer)
	for search, want := range []struct{ rows, requests int }{{2, 2}, {5, 3}, {5, 3}} {
		urls := searchedURLs(t.Context(), t, swarm, twoWordRequest())
		asked := peer.requests()
		if len(urls) != want.rows || len(asked) != want.requests {
			t.Fatalf("search %d: rows = %d, requests = %d", search, len(urls), len(asked))
		}
		if !slices.Equal(asked[len(asked)-1].URLs, peer.joined) {
			t.Fatalf("search %d: last request = %+v", search, asked[len(asked)-1])
		}
	}
}

func TestFirstRoundWithoutRowsIsAskedAgain(t *testing.T) {
	peer := &twoRoundPeer{t: t}
	swarm := cachingSearcher(t, peer)
	searchedURLs(t.Context(), t, swarm, twoWordRequest())
	searchedURLs(t.Context(), t, swarm, twoWordRequest())
	if asked := peer.requests(); len(asked) != 2 {
		t.Fatalf("requests = %d", len(asked))
	}
}

func TestInterruptedFirstRoundIsAskedAgain(t *testing.T) {
	peer := &twoRoundPeer{t: t, rows: numberedHashes("row", secondRoundRowTarget)}
	ctx, cancel := context.WithCancel(t.Context())
	swarm := cachingSearcher(t, peer)
	swarm.observeReceivedResources = func(context.Context, int) { cancel() }
	searchedURLs(ctx, t, swarm, twoWordRequest())
	searchedURLs(t.Context(), t, swarm, twoWordRequest())
	if asked := peer.requests(); len(asked) != 2 {
		t.Fatalf("requests = %d", len(asked))
	}
}

func TestDifferentRequestsDoNotShareAFirstRound(t *testing.T) {
	for name, change := range map[string]func(*searchcore.Request){
		"language":  func(req *searchcore.Request) { req.Language = "de" },
		"file type": func(req *searchcore.Request) { req.FileType = "pdf" },
		"host":      func(req *searchcore.Request) { req.SiteHost = "example.test" },
		"exclusion": func(req *searchcore.Request) { req.ExcludedTerms = []string{"slate"} },
		"words":     func(req *searchcore.Request) { req.Terms = []string{"zephyr", "slate"} },
		"rows":      func(req *searchcore.Request) { req.Limit = 20 },
	} {
		t.Run(name, func(t *testing.T) {
			peer := &twoRoundPeer{t: t, rows: numberedHashes("row", secondRoundRowTarget)}
			swarm := cachingSearcher(t, peer)
			searchedURLs(t.Context(), t, swarm, twoWordRequest())
			changed := twoWordRequest()
			change(&changed)
			searchedURLs(t.Context(), t, swarm, changed)
			if asked := peer.requests(); len(asked) != 2 {
				t.Fatalf("requests = %d", len(asked))
			}
		})
	}
}

func TestWordVariantDoesNotShareAFirstRoundWithTheSameExactWord(t *testing.T) {
	req := searchcore.Request{Terms: []string{"zephyrs"}, Limit: 10}
	exact := firstRoundKey(req, "freeworld", identityQueryMatchEvidenceBinding(req.Terms))
	variant := firstRoundKey(
		req, "freeworld", singleWordMorphologyQueryMatchEvidenceBinding("zephyrs", "zephyr"),
	)
	if exact == variant {
		t.Fatalf("shared key %q", exact)
	}
}

func TestRecalledFirstRoundRepeatsPeerFailuresWithoutReputation(t *testing.T) {
	answering := &twoRoundPeer{t: t, rows: numberedHashes("row", secondRoundRowTarget)}
	config := onePeerConfig(t, answering)
	failing := &http.Client{Transport: roundTripFunc(
		func(r *http.Request) (*http.Response, error) {
			if r.URL.Port() == "8109" {
				return fanOutReply(http.StatusInternalServerError, ""), nil
			}

			return config.Client.Transport.RoundTrip(r)
		},
	)}
	observations := &capturedReputationObservations{}
	swarm := NewSearcher(Config{
		Client:      failing,
		NetworkName: "freeworld",
		Peers: fakePeerSource{peers: append(
			config.Peers.(fakePeerSource).peers,
			serverSeedWithHash(t, "http://192.0.2.1:8109", hashFor("failing")),
		)},
		MaxPeers:               2,
		Redundancy:             2,
		ReputationObservations: observations,
		CacheFirstRounds:       true,
	})
	for search := range 2 {
		response, err := swarm.Search(t.Context(), twoWordRequest())
		if err != nil {
			t.Fatalf("Search: %v", err)
		}
		if len(response.PartialFailures) != 1 ||
			response.PartialFailures[0].Source != hashFor("failing").String() {
			t.Fatalf("search %d: failures = %+v", search, response.PartialFailures)
		}
	}
	if len(observations.batches) != 1 {
		t.Fatalf("observation batches = %d", len(observations.batches))
	}
}

func TestParallelRepeatsStoreASecondRoundAnswerOnce(t *testing.T) {
	peer := &twoRoundPeer{
		t: t, rows: numberedHashes("row", 2), joined: numberedHashes("join", 3),
		secondRoundFailures: 1,
	}
	swarm := cachingSearcher(t, peer)
	searchedURLs(t.Context(), t, swarm, twoWordRequest())
	var searches sync.WaitGroup
	for range 4 {
		searches.Go(func() {
			if _, err := swarm.Search(t.Context(), twoWordRequest()); err != nil {
				t.Errorf("Search: %v", err)
			}
		})
	}
	searches.Wait()
	for _, round := range swarm.firstRounds.rounds {
		if len(round.results) != 2 || len(round.pending) != 0 {
			t.Fatalf("results = %d, pending = %d", len(round.results), len(round.pending))
		}
	}
	if urls := searchedURLs(t.Context(), t, swarm, twoWordRequest()); len(urls) != 5 {
		t.Fatalf("rows = %d", len(urls))
	}
}

func roundWithRow(t *testing.T, name string) firstRound {
	t.Helper()

	return firstRound{
		finishedAt: time.Now(),
		results: []peerSearchResult{{response: yagoproto.SearchResponse{
			Resources: []yagomodel.URIMetadataRow{
				metadataRow(t, hashFor(name), "https://example.test/"+name, name),
			},
		}}},
	}
}

func recalled(cache *firstRoundCache, key string) bool {
	_, found := cache.recall(key)

	return found
}

func roundWaitingFor(t *testing.T, name string, peer string) firstRound {
	t.Helper()
	round := roundWithRow(t, name)
	round.pending = []peerSearchJob{{
		peer:    yagomodel.Seed{Hash: hashFor(peer)},
		request: yagoproto.SearchRequest{URLs: numberedHashes(peer, 3)},
	}}

	return round
}

func answerFrom(t *testing.T, peer string) peerSearchResult {
	t.Helper()
	answer := roundWithRow(t, peer).results[0]
	answer.peer.Hash = hashFor(peer)

	return answer
}

func TestSecondRoundAnswerCompletesOnlyTheRoundThatAsked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := newFirstRoundCache()
		replaced := roundWaitingFor(t, "replaced", "late")
		cache.keep("query", replaced)
		time.Sleep(time.Nanosecond)
		current := roundWaitingFor(t, "current", "late")
		cache.keep("query", current)
		for _, search := range []struct {
			asked            firstRound
			results, pending int
		}{{replaced, 1, 1}, {current, 2, 0}} {
			cache.complete("query", search.asked, []peerSearchResult{answerFrom(t, "late")})
			round, _ := cache.recall("query")
			if len(round.results) != search.results || len(round.pending) != search.pending {
				t.Fatalf("results = %d, pending = %d", len(round.results), len(round.pending))
			}
		}
	})
}

func TestFirstRoundCacheChargesTheMemoryOfPropertiesAndPeers(t *testing.T) {
	charged := func(round firstRound) int {
		cache := newFirstRoundCache()
		cache.keep("query", round)

		return cache.bytes
	}
	plain := charged(roundWaitingFor(t, "row", "late"))

	properties := roundWaitingFor(t, "row", "late")
	for number := range 100 {
		properties.results[0].response.Resources[0].Properties[strconv.Itoa(number)] = ""
	}
	if extra := charged(properties) - plain; extra < 100*2*int(reflect.TypeFor[string]().Size()) {
		t.Fatalf("100 properties = %d bytes", extra)
	}

	news := yagomodel.Some(strings.Repeat("n", 1000))
	answering := roundWaitingFor(t, "row", "late")
	answering.results[0].peer.News = news
	if extra := charged(answering) - plain; extra != 1000 {
		t.Fatalf("answering peer = %d bytes", extra)
	}
	waiting := roundWaitingFor(t, "row", "late")
	waiting.pending[0].peer.News = news
	if extra := charged(waiting) - plain; extra != 1000 {
		t.Fatalf("pending peer = %d bytes", extra)
	}

	positions := roundWaitingFor(t, "row", "late")
	positions.results[0].response.ResourceEvidence = map[yagomodel.Hash]yagoproto.QueryMatchEvidence{
		hashFor("row"): {RequirementOrdinals: make([]int, 100)},
	}
	if extra := charged(positions) - plain; extra < 100*int(reflect.TypeFor[int]().Size()) {
		t.Fatalf("100 positions = %d bytes", extra)
	}
}

func TestCompletedSecondRoundRequestIsNoLongerCharged(t *testing.T) {
	cache := newFirstRoundCache()
	asked := roundWaitingFor(t, "row", "late")
	cache.keep("query", asked)
	cache.complete("query", asked, []peerSearchResult{answerFrom(t, "late")})
	completed := roundWithRow(t, "row")
	completed.results = append(completed.results, answerFrom(t, "late"))
	fresh := newFirstRoundCache()
	fresh.keep("query", completed)
	if cache.bytes != fresh.bytes {
		t.Fatalf("completed round = %d bytes, want %d", cache.bytes, fresh.bytes)
	}
}

func TestFirstRoundExpiresFiveMinutesAfterItFinished(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := newFirstRoundCache()
		round := roundWaitingFor(t, "row", "late")
		cache.keep("query", round)
		time.Sleep(firstRoundLifetime - time.Nanosecond)
		if !recalled(cache, "query") {
			t.Fatal("round expired early")
		}
		late := answerFrom(t, "late")
		cache.complete("query", round, []peerSearchResult{late, late})
		if round, _ := cache.recall("query"); len(round.results) != 2 || len(round.pending) != 0 {
			t.Fatalf("results = %d, pending = %d", len(round.results), len(round.pending))
		}
		time.Sleep(time.Nanosecond)
		if recalled(cache, "query") {
			t.Fatal("expired round recalled")
		}
	})
}

func TestFirstRoundCacheDropsTheOldestRoundAboveTheEntryLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := newFirstRoundCache()
		for number := range firstRoundEntryLimit {
			cache.keep(strconv.Itoa(number), roundWithRow(t, "row"))
			time.Sleep(time.Second)
		}
		if !recalled(cache, "0") {
			t.Fatal("round dropped at the limit")
		}
		cache.keep("new", roundWithRow(t, "row"))
		if recalled(cache, "0") || !recalled(cache, "1") || !recalled(cache, "new") {
			t.Fatal("the oldest round did not leave alone")
		}
	})
}

func TestFirstRoundCacheDropsTheOldestRoundAboveTheByteLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := newFirstRoundCache()
		old := roundWithRow(t, "row")
		cache.keep("old", old)
		time.Sleep(time.Second)
		cache.keep("middle", roundWithRow(t, "row"))
		time.Sleep(time.Second)
		cache.keep("middle", roundWithRow(t, "row"))
		spare := firstRoundByteLimit - cache.bytes - cache.rounds["old"].bytes + len("old")
		cache.keep(strings.Repeat("n", spare), roundWithRow(t, "row"))
		if cache.bytes != firstRoundByteLimit || !recalled(cache, "old") {
			t.Fatalf("bytes = %d, limit = %d", cache.bytes, firstRoundByteLimit)
		}
		cache.complete("old", old, nil)
		cache.keep("x", roundWithRow(t, "row"))
		if recalled(cache, "old") || !recalled(cache, "middle") || !recalled(cache, "x") {
			t.Fatal("the oldest round did not leave alone")
		}
	})
}

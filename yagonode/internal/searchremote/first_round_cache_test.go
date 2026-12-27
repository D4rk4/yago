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

func TestRecalledRowsCountAgainstTheRowLimitOfTheQuery(t *testing.T) {
	peer := &twoRoundPeer{
		t: t, rows: numberedHashes("row", 2), joined: numberedHashes("join", 3),
		secondRoundFailures: 1,
	}
	swarm := cachingSearcher(t, peer)
	req := twoWordRequest()
	searchedURLs(t.Context(), t, swarm, req)
	swarm.report = newFanOutReport()
	for _, limit := range []struct{ remaining, rows int }{{1, 2}, {2, 2}, {3, 3}} {
		budget := newRemoteQueryBudget()
		budget.resultEntriesRemaining = limit.remaining
		response, _ := swarm.searchExact(
			t.Context(), req, identityQueryMatchEvidenceBinding(req.Terms),
			&reputationSession{}, budget,
		)
		if len(response.Results) != limit.rows {
			t.Fatalf("remaining %d: rows = %d", limit.remaining, len(response.Results))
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

func TestFirstRoundKeySeparatesQueryConditions(t *testing.T) {
	base := searchcore.Request{Terms: []string{"amber", "lantern"}, Limit: 10}
	for name, change := range map[string]func(*searchcore.Request){
		"required phrase":   func(req *searchcore.Request) { req.RequiredPhrases = []string{"amber lantern"} },
		"excluded phrase":   func(req *searchcore.Request) { req.ExcludedPhrases = []string{"amber lantern"} },
		"required literal":  func(req *searchcore.Request) { req.RequiredLiterals = []string{"c#"} },
		"required adjacent": func(req *searchcore.Request) { req.RequiredAdjacent = []string{"usb-c"} },
		"excluded literal":  func(req *searchcore.Request) { req.ExcludedLiterals = []string{"c++"} },
		"excluded URL":      func(req *searchcore.Request) { req.ExcludedInURL = []string{"forum"} },
		"excluded TLD":      func(req *searchcore.Request) { req.ExcludedTLD = []string{"test"} },
		"excluded type":     func(req *searchcore.Request) { req.ExcludedFileTypes = []string{"pdf"} },
		"excluded language": func(req *searchcore.Request) { req.ExcludedLanguages = []string{"ru"} },
		"excluded author":   func(req *searchcore.Request) { req.ExcludedAuthors = []string{"writer"} },
	} {
		t.Run(name, func(t *testing.T) {
			changed := base
			change(&changed)
			binding := identityQueryMatchEvidenceBinding(base.Terms)
			if firstRoundKey(
				base,
				"freeworld",
				binding,
			) == firstRoundKey(
				changed,
				"freeworld",
				binding,
			) {
				t.Fatal("condition did not change first round identity")
			}
		})
	}
}

func TestFirstRoundKeySeparatesShortWordMeaning(t *testing.T) {
	first := searchcore.RequestWithParsedQuery(searchcore.Request{Query: "amber a lantern"})
	second := searchcore.RequestWithParsedQuery(searchcore.Request{Query: "amber A lantern"})
	binding := identityQueryMatchEvidenceBinding(first.Terms)
	if firstRoundKey(first, "freeworld", binding) == firstRoundKey(second, "freeworld", binding) {
		t.Fatal("short word meaning did not change first round identity")
	}
}

func TestFirstRoundCacheSeparatesShortWordMeaning(t *testing.T) {
	peer := &twoRoundPeer{t: t, rows: numberedHashes("row", secondRoundRowTarget)}
	swarm := cachingSearcher(t, peer)
	first := searchcore.RequestWithParsedQuery(
		searchcore.Request{Query: "amber a lantern", Limit: 10},
	)
	second := searchcore.RequestWithParsedQuery(
		searchcore.Request{Query: "amber A lantern", Limit: 10},
	)
	searchedURLs(t.Context(), t, swarm, first)
	searchedURLs(t.Context(), t, swarm, second)
	searchedURLs(t.Context(), t, swarm, second)
	if asked := peer.requests(); len(asked) != 2 {
		t.Fatalf("requests = %d, want separate queries and one cache hit", len(asked))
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

func roundWaitingForLatePeer(t *testing.T, name string) firstRound {
	t.Helper()
	round := roundWithRow(t, name)
	round.pending = []peerSearchJob{{
		peer:    yagomodel.Seed{Hash: hashFor("late")},
		request: yagoproto.SearchRequest{URLs: numberedHashes("late", 3)},
	}}

	return round
}

func answerFromLatePeer(t *testing.T) peerSearchResult {
	t.Helper()
	answer := roundWithRow(t, "late").results[0]
	answer.peer.Hash = hashFor("late")

	return answer
}

func TestSecondRoundAnswerCompletesOnlyTheRoundThatAsked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := newFirstRoundCache()
		replaced := roundWaitingForLatePeer(t, "replaced")
		cache.keep("query", replaced)
		time.Sleep(time.Nanosecond)
		current := roundWaitingForLatePeer(t, "current")
		cache.keep("query", current)
		for _, search := range []struct {
			asked            firstRound
			results, pending int
		}{{replaced, 1, 1}, {current, 2, 0}} {
			cache.complete("query", search.asked, []peerSearchResult{answerFromLatePeer(t)})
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
	plain := charged(roundWaitingForLatePeer(t, "row"))

	properties := roundWaitingForLatePeer(t, "row")
	for number := range 100 {
		properties.results[0].response.Resources[0].Properties[strconv.Itoa(number)] = ""
	}
	if extra := charged(properties) - plain; extra < 100*2*int(reflect.TypeFor[string]().Size()) {
		t.Fatalf("100 properties = %d bytes", extra)
	}

	news := yagomodel.Some(strings.Repeat("n", 1000))
	answering := roundWaitingForLatePeer(t, "row")
	answering.results[0].peer.News = news
	if extra := charged(answering) - plain; extra != 1000 {
		t.Fatalf("answering peer = %d bytes", extra)
	}
	waiting := roundWaitingForLatePeer(t, "row")
	waiting.pending[0].peer.News = news
	if extra := charged(waiting) - plain; extra != 1000 {
		t.Fatalf("pending peer = %d bytes", extra)
	}

	positions := roundWaitingForLatePeer(t, "row")
	positions.results[0].response.ResourceEvidence = map[yagomodel.Hash]yagoproto.QueryMatchEvidence{
		hashFor("row"): {RequirementOrdinals: make([]int, 100)},
	}
	if extra := charged(positions) - plain; extra < 100*int(reflect.TypeFor[int]().Size()) {
		t.Fatalf("100 positions = %d bytes", extra)
	}
}

func TestCompletedSecondRoundRequestIsNoLongerCharged(t *testing.T) {
	cache := newFirstRoundCache()
	asked := roundWaitingForLatePeer(t, "row")
	cache.keep("query", asked)
	cache.complete("query", asked, []peerSearchResult{answerFromLatePeer(t)})
	completed := roundWithRow(t, "row")
	completed.results = append(completed.results, answerFromLatePeer(t))
	fresh := newFirstRoundCache()
	fresh.keep("query", completed)
	if cache.bytes != fresh.bytes {
		t.Fatalf("completed round = %d bytes, want %d", cache.bytes, fresh.bytes)
	}
}

func TestCompletedRoundDoesNotKeepWordLists(t *testing.T) {
	cache := newFirstRoundCache()
	asked := roundWaitingForLatePeer(t, "row")
	cache.keep("query", asked)
	answer := answerFromLatePeer(t)
	answer.response.IndexAbstract = map[yagomodel.Hash]string{hashFor("word"): "list"}
	cache.complete("query", asked, []peerSearchResult{answer})
	round, _ := cache.recall("query")
	if len(round.results) != 2 || round.results[1].response.IndexAbstract != nil {
		t.Fatalf("results = %d", len(round.results))
	}
}

func TestAnswersOfOneSecondRoundAreChargedTogether(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := newFirstRoundCache()
		cache.keep("older", roundWithRow(t, "row"))
		time.Sleep(time.Second)
		asked := roundWaitingForLatePeer(t, "row")
		asked.pending = append(asked.pending, peerSearchJob{
			peer:    yagomodel.Seed{Hash: hashFor("listed")},
			request: yagoproto.SearchRequest{URLs: numberedHashes("listed", 100)},
		})
		cache.keep("query", asked)
		spare := firstRoundByteLimit - cache.bytes - cache.rounds["older"].bytes + len("older")
		cache.keep(strings.Repeat("n", spare), roundWithRow(t, "row"))
		larger := answerFromLatePeer(t)
		larger.peer.News = yagomodel.Some(strings.Repeat("n", 1000))
		smaller := answerFromLatePeer(t)
		smaller.peer.Hash = hashFor("listed")
		cache.complete("query", asked, []peerSearchResult{larger, smaller})
		if !recalled(cache, "older") || cache.bytes > firstRoundByteLimit {
			t.Fatalf("bytes = %d, limit = %d", cache.bytes, firstRoundByteLimit)
		}
	})
}

func TestFirstRoundExpiresFiveMinutesAfterItFinished(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := newFirstRoundCache()
		round := roundWaitingForLatePeer(t, "row")
		cache.keep("query", round)
		time.Sleep(firstRoundLifetime - time.Nanosecond)
		if !recalled(cache, "query") {
			t.Fatal("round expired early")
		}
		late := answerFromLatePeer(t)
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

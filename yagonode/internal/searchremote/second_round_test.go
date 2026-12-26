package searchremote

import (
	"net/http"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagoproto"
)

type twoRoundPeer struct {
	t      *testing.T
	rows   []yagomodel.Hash
	joined []yagomodel.Hash

	secondRoundFailures int
	secondRoundStalls   bool

	mu    sync.Mutex
	asked []yagoproto.SearchRequest
}

func (p *twoRoundPeer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	request, err := yagoproto.ParseSearchRequest(r.Context(), r.URL.Query())
	if err != nil {
		p.t.Errorf("parse search request: %v", err)
	}
	p.mu.Lock()
	p.asked = append(p.asked, request)
	fails := len(request.URLs) > 0 && p.secondRoundFailures > 0
	if fails {
		p.secondRoundFailures--
	}
	p.mu.Unlock()
	if fails {
		w.WriteHeader(http.StatusInternalServerError)

		return
	}
	if len(request.URLs) > 0 && p.secondRoundStalls {
		<-r.Context().Done()

		return
	}
	if len(request.URLs) > 0 {
		writeFixtureResponse(p.t, w, p.answer(request.URLs, nil).Encode().Encode())

		return
	}
	list := yagomodel.EncodeSearchIndexAbstract(slices.Concat(p.rows, p.joined))
	abstracts := make(map[yagomodel.Hash]string, len(request.Query))
	for _, word := range request.Query {
		abstracts[word] = list
	}
	writeFixtureResponse(p.t, w, p.answer(p.rows, abstracts).Encode().Encode())
}

func (p *twoRoundPeer) answer(
	hashes []yagomodel.Hash,
	abstracts map[yagomodel.Hash]string,
) yagoproto.SearchResponse {
	rows := make([]yagomodel.URIMetadataRow, 0, len(hashes))
	for _, hash := range hashes {
		rows = append(rows, metadataRow(
			p.t, hash, "https://example.test/"+hash.String(), "Zephyr basalt",
		))
	}

	return yagoproto.SearchResponse{Count: len(rows), Resources: rows, IndexAbstract: abstracts}
}

func (p *twoRoundPeer) requests() []yagoproto.SearchRequest {
	p.mu.Lock()
	defer p.mu.Unlock()

	return slices.Clone(p.asked)
}

func numberedHashes(prefix string, total int) []yagomodel.Hash {
	hashes := make([]yagomodel.Hash, 0, total)
	for number := range total {
		hashes = append(hashes, hashFor(prefix+strconv.Itoa(100+number)))
	}

	return hashes
}

func twoWordRequest() searchcore.Request {
	return searchcore.Request{
		Terms:  []string{"zephyr", "basalt"},
		Source: searchcore.SourceGlobal,
		Limit:  10,
	}
}

func TestSecondRoundRunsOnlyBelowTheRowTarget(t *testing.T) {
	for rows, requests := range map[int]int{secondRoundRowTarget - 1: 2, secondRoundRowTarget: 1} {
		t.Run(strconv.Itoa(rows), func(t *testing.T) {
			peer := &twoRoundPeer{
				t:      t,
				rows:   numberedHashes("row", rows),
				joined: numberedHashes("join", 1),
			}
			swarm := NewSearcher(onePeerConfig(t, peer))
			if _, err := swarm.Search(t.Context(), twoWordRequest()); err != nil {
				t.Fatalf("Search: %v", err)
			}
			if asked := peer.requests(); len(asked) != requests {
				t.Fatalf("requests = %d, want %d", len(asked), requests)
			}
		})
	}
}

func TestSecondRoundAsksOnlyForURLsThatTheFirstRoundDidNotReturn(t *testing.T) {
	peer := &twoRoundPeer{
		t:      t,
		rows:   numberedHashes("aaa", 9),
		joined: numberedHashes("join", 12),
	}
	response, err := NewSearcher(onePeerConfig(t, peer)).Search(t.Context(), twoWordRequest())
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	asked := peer.requests()
	if len(asked) != 2 || !slices.Equal(asked[1].URLs, peer.joined[:10]) {
		t.Fatalf("asked = %+v", asked)
	}
	if response.TotalResults != 19 {
		t.Fatalf("total results = %d", response.TotalResults)
	}
}

func TestSecondRoundAsksNothingWhenTheFirstRoundReturnedEveryJoinedURL(t *testing.T) {
	peer := &twoRoundPeer{t: t, rows: numberedHashes("row", 3)}
	response, err := NewSearcher(onePeerConfig(t, peer)).Search(t.Context(), twoWordRequest())
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if asked := peer.requests(); len(asked) != 1 || response.TotalResults != 3 {
		t.Fatalf("requests = %d, total results = %d", len(asked), response.TotalResults)
	}
}

func TestSecondRoundJoinsLongWordLists(t *testing.T) {
	peer := &twoRoundPeer{t: t, joined: numberedHashes("j", 20_000)}
	catalog, failures := primaryIndexAbstractCatalogWithinBudget(
		[]peerSearchResult{{response: peer.answer(nil, map[yagomodel.Hash]string{
			hashFor("word"): yagomodel.EncodeSearchIndexAbstract(peer.joined),
		})}},
		[]yagomodel.Hash{hashFor("word")},
		newRemoteQueryBudget(),
	)
	if len(failures) != 0 || len(catalog.terms[hashFor("word")]) != len(peer.joined) {
		t.Fatalf("joined = %d, failures = %v", len(catalog.terms[hashFor("word")]), failures)
	}
}

func TestSwarmLimitInTheSecondRoundKeepsTheFirstRoundRows(t *testing.T) {
	peer := &twoRoundPeer{
		t: t, rows: numberedHashes("row", 2), joined: numberedHashes("join", 3),
		secondRoundStalls: true,
	}
	config := onePeerConfig(t, peer)
	config.OverallTimeout = 200 * time.Millisecond
	response, err := NewSearcher(config).Search(t.Context(), twoWordRequest())
	if err != nil || len(response.Results) != 2 || len(peer.requests()) != 2 {
		t.Fatalf("requests = %d, response = %+v, err = %v", len(peer.requests()), response, err)
	}
}

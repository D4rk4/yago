package searchremote

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagoproto"
)

func TestHasLongerSwarmWord(t *testing.T) {
	for _, tc := range []struct {
		name  string
		terms []string
		want  bool
	}{
		{"no words", nil, false},
		{"single rune and blanks", []string{" ", "x", "  λ  "}, false},
		{"longer word", []string{"x", "  λμ  "}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasLongerSwarmWord(tc.terms); got != tc.want {
				t.Fatalf("longer = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestSwarmQueryWordsKeepOnlyContentWordsAndTheirPositions(t *testing.T) {
	for _, scenario := range []struct {
		name      string
		terms     []string
		words     []string
		positions []int
	}{
		{
			name:      "mixed",
			terms:     []string{"how", "zephyr", "is", "basalt"},
			words:     []string{"zephyr", "basalt"},
			positions: []int{1, 3},
		},
		{
			name:      "blank words hold no position",
			terms:     []string{" ", "the", "", "zephyr"},
			words:     []string{"zephyr"},
			positions: []int{1},
		},
		{
			name:      "repeated words keep their positions",
			terms:     []string{"zephyr", "of", "zephyr"},
			words:     []string{"zephyr", "zephyr"},
			positions: []int{0, 2},
		},
		{name: "short word with content", terms: []string{"c", "tutorial"}, words: []string{"tutorial"}, positions: []int{1}},
		{name: "short digit with content", terms: []string{"raspberry", "pi", "4"}, words: []string{"raspberry", "pi"}, positions: []int{0, 1}},
		{name: "short word alone", terms: []string{"c"}, words: []string{"c"}},
		{name: "only content", terms: []string{"zephyr", "basalt"}, words: []string{"zephyr", "basalt"}},
		{name: "only function words", terms: []string{"to", "be"}, words: []string{"to", "be"}},
		{name: "short with only longer function words", terms: []string{"c", "the"}, words: []string{"the"}, positions: []int{1}},
		{name: "blank with only longer function words", terms: []string{" ", "c", "the"}, words: []string{"the"}, positions: []int{1}},
		{name: "empty"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			words := selectSwarmQueryWords(scenario.terms)
			if !slices.Equal(words.terms, scenario.words) ||
				!slices.Equal(words.positions, scenario.positions) {
				t.Fatalf("words = %q at %v", words.terms, words.positions)
			}
		})
	}
}

type evidencePeer struct {
	t        *testing.T
	ordinals []int

	mu    sync.Mutex
	asked []yagoproto.SearchRequest
}

func (p *evidencePeer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	request, err := yagoproto.ParseSearchRequest(r.Context(), r.URL.Query())
	if err != nil {
		p.t.Errorf("parse search request: %v", err)
	}
	p.mu.Lock()
	p.asked = append(p.asked, request)
	p.mu.Unlock()
	positions := make([]yagoproto.QueryRequirementPositions, 0, len(p.ordinals))
	for _, ordinal := range p.ordinals {
		positions = append(positions, yagoproto.QueryRequirementPositions{
			Ordinal: ordinal, Positions: []int{4 + 2*ordinal},
		})
	}
	hash := hashFor("doc")
	writeFixtureResponse(p.t, w, yagoproto.SearchResponse{
		Count: 1,
		Resources: []yagomodel.URIMetadataRow{
			metadataRow(p.t, hash, "https://example.test/zephyr", "Title"),
		},
		ResourceEvidence: map[yagomodel.Hash]yagoproto.QueryMatchEvidence{
			hash: {
				Version:             yagoproto.QueryMatchEvidenceVersion,
				Analyzer:            "en",
				RequirementOrdinals: p.ordinals,
				AbsentOrdinals:      []int{},
				FieldPositions: []yagoproto.QueryFieldPositions{
					{Field: "body", Requirements: positions},
				},
			},
		},
	}.Encode().Encode())
}

func onePeerConfig(t *testing.T, peer http.Handler) Config {
	t.Helper()
	server := httptest.NewServer(peer)
	t.Cleanup(server.Close)

	return Config{
		Client:      server.Client(),
		NetworkName: "freeworld",
		Peers:       fakePeerSource{peers: []yagomodel.Seed{serverSeed(t, server.URL)}},
		MaxPeers:    1,
		Redundancy:  1,
		Concurrency: 1,
	}
}

func TestSwarmSearchSendsContentWordsAndAnswersTheOriginalQuery(t *testing.T) {
	peer := &evidencePeer{t: t, ordinals: []int{0, 1}}
	request := searchcore.Request{
		Terms:  []string{"how", "zephyr", "is", "basalt"},
		Source: searchcore.SourceGlobal,
		Limit:  10,
	}
	response, err := NewSearcher(onePeerConfig(t, peer)).Search(t.Context(), request)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(peer.asked) != 1 ||
		!slices.Equal(peer.asked[0].Query, termHashes([]string{"zephyr", "basalt"})) ||
		!slices.Equal(peer.asked[0].EvidenceTerms, []string{"zephyr", "basalt"}) {
		t.Fatalf("asked = %+v", peer.asked)
	}
	if !slices.Equal(response.Request.Terms, request.Terms) {
		t.Fatalf("response terms = %q", response.Request.Terms)
	}
	if len(response.Results) != 1 ||
		!slices.Equal(response.Results[0].EvidenceRequirementOrdinals, []int{1, 3}) {
		t.Fatalf("results = %+v", response.Results)
	}
}

func TestWordVariantsOfOneContentWordKeepItsOriginalPosition(t *testing.T) {
	peer := &evidencePeer{t: t, ordinals: []int{0}}
	config := onePeerConfig(t, peer)
	config.ExpandWord = func(word string) []string { return []string{word, word + "s"} }
	response, err := NewSearcher(config).Search(t.Context(), searchcore.Request{
		Terms: []string{"how", "zephyr"}, Source: searchcore.SourceGlobal, Limit: 10,
	})
	if err != nil || len(peer.asked) != 2 || len(response.Results) != 1 ||
		!slices.Equal(response.Results[0].EvidenceRequirementOrdinals, []int{1}) {
		t.Fatalf("asked = %d, response = %+v, err = %v", len(peer.asked), response, err)
	}
}

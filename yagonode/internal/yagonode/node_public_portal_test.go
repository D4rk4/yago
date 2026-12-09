package yagonode

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/publicportal"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

type stubPortalSearcher struct {
	response            searchcore.Response
	err                 error
	gotRequest          searchcore.Request
	gotProgressObserver bool
}

func (s *stubPortalSearcher) Search(
	ctx context.Context,
	req searchcore.Request,
) (searchcore.Response, error) {
	s.gotRequest = req
	s.gotProgressObserver = searchcore.SearchProgressObserverFrom(ctx) != nil

	return s.response, s.err
}

func TestPortalSourceMapsAndMarksResults(t *testing.T) {
	t.Parallel()

	searcher := &stubPortalSearcher{response: searchcore.Response{
		TotalResults: 3,
		Availability: searchcore.ResultAvailability{Materialized: 3, Exhausted: true},
		Request:      searchcore.Request{Terms: []string{"internet", "company"}},
		Results: []searchcore.Result{
			// A local hit in a global search carries the request source.
			{
				DocumentID: "http://a/1",
				Analyzer:   "en",
				Title:      "local",
				URL:        "http://a/1",
				DisplayURL: "a/1",
				Host:       "a",
				Language:   "en",
				Source:     searchcore.SourceGlobal,
				BodyQueryMatches: []searchcore.QueryMatch{
					{Start: 100, End: 108},
					{Start: 109, End: 116},
				},
			},
			{
				Title: "web", URL: "http://b/2", DisplayURL: "b/2",
				Host: "b", Language: "en", Source: searchcore.SourceWeb,
			},
			{
				Title: "peer", URL: "http://c/3", DisplayURL: "c/3",
				Host: "c", Language: "ru", Source: searchcore.SourceRemote,
			},
		},
	}}

	results, err := newPortalSource(searcher).Search(context.Background(), "go", "", 20, 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	assertPortalSearchWindow(t, searcher, results)
	assertPortalSearchProvenance(t, results)
	assertPortalSearchCachedLinks(t, results)
}

func TestPortalSourceDisplaysImportedTitleArray(t *testing.T) {
	t.Parallel()

	snippet := `["A displayed title"]`
	searcher := &stubPortalSearcher{response: searchcore.Response{
		Request: searchcore.Request{Terms: []string{"displayed"}},
		Results: []searchcore.Result{
			{
				Title:   `["A displayed title", "An alternate title"]`,
				Snippet: snippet,
				QueryMatches: []searchcore.QueryMatch{
					{
						Start: strings.Index(snippet, "displayed"),
						End:   strings.Index(snippet, "displayed") + len("displayed"),
					},
				},
				URL: "https://example.org/page",
			},
		},
	}}
	results, err := newPortalSource(searcher).Search(t.Context(), "displayed", "", 0, 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(results.Results) != 1 || results.Results[0].Title != "A displayed title" ||
		results.Results[0].Snippet != "A displayed title" ||
		string(results.Results[0].SnippetHTML) != "A <mark>displayed</mark> title" {
		t.Fatalf("portal titles = %#v", results.Results)
	}
}

func TestPortalSourcePassesExplicitWebSearchConsent(t *testing.T) {
	t.Parallel()

	for _, consented := range []bool{false, true} {
		searcher := &stubPortalSearcher{}
		if consented {
			_, err := newPortalSource(searcher).SearchWithWebConsent(
				t.Context(), "sample", "", 0, 10, true,
			)
			if err != nil {
				t.Fatalf("consented search: %v", err)
			}
		} else {
			_, err := newPortalSource(searcher).Search(t.Context(), "sample", "", 0, 10)
			if err != nil {
				t.Fatalf("unconsented search: %v", err)
			}
		}
		if searcher.gotRequest.AllowWebFallback != consented {
			t.Fatalf(
				"consent=%v, request consent=%v",
				consented,
				searcher.gotRequest.AllowWebFallback,
			)
		}
	}
}

func assertPortalSearchWindow(
	t *testing.T,
	searcher *stubPortalSearcher,
	results publicportal.SearchResults,
) {
	t.Helper()
	if results.TotalResults != 3 || len(results.Results) != 3 ||
		results.Availability.Materialized != 3 || !results.Availability.Exhausted {
		t.Fatalf("unexpected results: %+v", results)
	}
	if searcher.gotRequest.Offset != 20 || searcher.gotRequest.Limit != 10 {
		t.Fatalf("offset=%d limit=%d, want the window forwarded to the searcher",
			searcher.gotRequest.Offset, searcher.gotRequest.Limit)
	}
	if searcher.gotRequest.Source != searchcore.SourceGlobal {
		t.Fatalf("source = %q, want global", searcher.gotRequest.Source)
	}
	if searcher.gotRequest.Verify != searchcore.VerifyFalse {
		t.Fatalf("verify = %q, want false", searcher.gotRequest.Verify)
	}
	if searcher.gotProgressObserver {
		t.Fatal("single-response portal search installed a progress observer")
	}
	if searcher.gotRequest.WithFacets || len(results.Facets) != 2 {
		t.Fatalf(
			"portal facets request=%v results=%+v",
			searcher.gotRequest.WithFacets,
			results.Facets,
		)
	}
	for _, facet := range results.Facets {
		if facet.Scope != "this visible result window" {
			t.Fatalf("derived facet scope = %q", facet.Scope)
		}
	}
}

func assertPortalSearchProvenance(t *testing.T, results publicportal.SearchResults) {
	t.Helper()
	if results.LocalCount != 1 || results.WebCount != 1 || results.PeerCount != 1 {
		t.Fatalf("provenance counts = %d/%d/%d, want 1/1/1",
			results.LocalCount, results.PeerCount, results.WebCount)
	}
	if results.Results[0].Provenance != "local" ||
		results.Results[1].Provenance != "web" ||
		results.Results[2].Provenance != "peer" {
		t.Fatalf("provenance labels = %q/%q/%q",
			results.Results[0].Provenance,
			results.Results[1].Provenance,
			results.Results[2].Provenance)
	}
}

func assertPortalSearchCachedLinks(t *testing.T, results publicportal.SearchResults) {
	t.Helper()
	if results.Results[0].CachedURL == "" {
		t.Fatal("locally stored result must carry a cached link (global-source local hit)")
	}
	cachedURL, err := url.Parse(results.Results[0].CachedURL)
	if err != nil || cachedURL.Query().Get("analyzer") != "en" ||
		cachedURL.Query().Get("start") != "100" || cachedURL.Query().Get("end") != "116" ||
		len(cachedURL.Query()["terms"]) != 2 {
		t.Fatalf("portal passage URL=%q error=%v", results.Results[0].CachedURL, err)
	}
	if results.Results[1].CachedURL != "" || results.Results[2].CachedURL != "" {
		t.Fatal("web and peer results must not carry cached links")
	}
}

func TestPortalSourceCarriesBoundedPartialFailureState(t *testing.T) {
	t.Parallel()

	searcher := &stubPortalSearcher{response: searchcore.Response{
		PartialFailures: []searchcore.PartialFailure{
			{Source: searchcore.PartialFailureSourceRemoteStage, Reason: "capacity detail"},
			{Source: searchcore.PartialFailureSourceWeb, Reason: "provider detail"},
			{Source: "AAAAAAAAAAAA", Reason: "peer detail"},
			{Source: "AAAAAAAAAAAA", Reason: "duplicate peer detail"},
		},
	}}
	results, err := newPortalSource(searcher).Search(t.Context(), "go", "", 0, 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if !results.Incomplete || !results.FederationUnavailable || results.PeersFailed != 1 {
		t.Fatalf("partial state = %+v", results)
	}
}

func TestPortalSourceMarksShardCoveragePartialWithoutCallingItSourceFailure(t *testing.T) {
	t.Parallel()

	searcher := &stubPortalSearcher{response: searchcore.Response{
		TotalResults: 1,
		Results: []searchcore.Result{{
			Title: "Sampled result", URL: "https://sample.example/result",
		}},
		Coverage: &searchcore.SearchCoverage{
			CompletedShards: 8, SampledShards: 8, TotalShards: 8, Complete: false,
		},
	}}
	results, err := newPortalSource(searcher).Search(t.Context(), "sample", "", 0, 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if results.Incomplete || !results.CoverageIncomplete || len(results.Results) != 1 {
		t.Fatalf("sampled coverage state = %+v", results)
	}
}

// TestPortalSourceDoesNotCallAQueryShapeMissIncomplete stops the portal
// contradicting itself. A modifier-only query such as "site:example.com" gives
// the DHT no word hash to send, and marking that incomplete printed "Some
// enabled search sources were unavailable ... Please try again" directly above
// the hint telling the reader to add a search word. Nothing was unavailable and
// no retry helps.
func TestPortalSourceDoesNotCallAQueryShapeMissIncomplete(t *testing.T) {
	t.Parallel()

	searcher := &stubPortalSearcher{response: searchcore.Response{
		PartialFailures: []searchcore.PartialFailure{
			{Source: searchcore.PartialFailureSourceQueryShape, Reason: "no query terms"},
		},
	}}
	results, err := newPortalSource(searcher).Search(t.Context(), "site:example.org", "", 0, 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if results.Incomplete || results.FederationUnavailable || results.PeersFailed != 0 {
		t.Fatalf("query-shape state = %+v, want a complete answer", results)
	}

	// The over-permitting guard: a real loss alongside it must still show.
	lost := &stubPortalSearcher{response: searchcore.Response{
		PartialFailures: []searchcore.PartialFailure{
			{Source: searchcore.PartialFailureSourceQueryShape, Reason: "no query terms"},
			{Source: searchcore.PartialFailureSourceRemoteYaCy, Reason: "no known peers"},
		},
	}}
	results, err = newPortalSource(lost).Search(t.Context(), "site:example.org", "", 0, 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if !results.Incomplete {
		t.Fatalf(
			"a lost peer alongside a query-shape note must still read incomplete: %+v",
			results,
		)
	}
}

func TestPortalSourceLabelsCorpusFacetPopulation(t *testing.T) {
	t.Parallel()

	searcher := &stubPortalSearcher{response: searchcore.Response{
		Facets: []searchcore.FacetGroup{{
			Name: "host", Terms: []searchcore.FacetTerm{{Term: "example.org", Count: 42}},
		}},
	}}
	results, err := newPortalSource(searcher).Search(t.Context(), "go", "", 0, 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(results.Facets) != 1 || results.Facets[0].Scope != "the local corpus" {
		t.Fatalf("corpus facet state = %+v", results.Facets)
	}
}

func TestPortalSourceCarriesRecoverySuggestion(t *testing.T) {
	t.Parallel()

	searcher := &stubPortalSearcher{response: searchcore.Response{
		TotalResults: 1,
		Results:      []searchcore.Result{{Title: "Golang", URL: "http://a/1"}},
		Recovered:    "fuzzy",
		DidYouMean:   "golang tutorial",
	}}

	results, err := newPortalSource(searcher).Search(context.Background(), "golnag", "", 0, 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if !results.Recovered || results.DidYouMean != "golang tutorial" {
		t.Fatalf("recovery not carried: %+v", results)
	}
	if results.DidYouMeanURL != "/?q=golang+tutorial" {
		t.Fatalf("did-you-mean url = %q", results.DidYouMeanURL)
	}
}

func TestPortalSourceCarriesTotalMissSuggestion(t *testing.T) {
	t.Parallel()

	searcher := &stubPortalSearcher{response: searchcore.Response{
		DidYouMean: "golang",
	}}
	results, err := newPortalSource(searcher).Search(
		context.Background(),
		"golnag",
		"",
		0,
		10,
	)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if results.Recovered || results.DidYouMean != "golang" ||
		results.DidYouMeanURL != "/?q=golang" {
		t.Fatalf("miss suggestion = %+v", results)
	}
}

func TestPortalSourceHintsFilterOnlyZeroResult(t *testing.T) {
	t.Parallel()

	searcher := &stubPortalSearcher{response: searchcore.Response{
		TotalResults: 0,
		Request:      searchcore.Request{FileType: "pdf"},
	}}
	hinted, err := newPortalSource(searcher).Search(context.Background(), "filetype:pdf", "", 0, 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if hinted.Hint == "" {
		t.Fatal("a filter-only zero-result query must carry a browse hint")
	}

	withResults := &stubPortalSearcher{response: searchcore.Response{
		TotalResults: 1,
		Results:      []searchcore.Result{{Title: "x", URL: "http://a/1"}},
		Request:      searchcore.Request{FileType: "pdf", Terms: []string{"go"}},
	}}
	plain, err := newPortalSource(withResults).Search(
		context.Background(), "go filetype:pdf", "", 0, 10,
	)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if plain.Hint != "" {
		t.Fatalf("a query with results must carry no hint, got %q", plain.Hint)
	}
}

func TestPortalSourceWrapsError(t *testing.T) {
	t.Parallel()

	searcher := &stubPortalSearcher{err: errors.New("boom")}
	if _, err := newPortalSource(
		searcher,
	).Search(context.Background(), "go", "", 0, 10); err == nil {
		t.Fatal("expected error")
	}
}

// TestFacetsFromResultsBackfillPeerAnswers pins SEARCH-36: a page answered by
// peers or the web carries no corpus facet counts, so the sidebar derives its
// groups from the visible rows instead of disappearing.
func TestFacetsFromResultsBackfillPeerAnswers(t *testing.T) {
	results := []searchcore.Result{
		{URL: "https://a.example/1", Host: "a.example", Language: "ru"},
		{URL: "https://a.example/2", Host: "a.example", Language: "ru"},
		{URL: "https://b.example/1", Host: "b.example", Language: "EN"},
		{URL: "https://c.example/1"},
	}
	groups := facetsFromResults(results)
	if len(groups) != 2 || groups[0].Name != "host" || groups[1].Name != "language" {
		t.Fatalf("groups = %+v", groups)
	}
	if groups[0].Terms[0].Term != "a.example" || groups[0].Terms[0].Count != 2 {
		t.Fatalf("host tally = %+v", groups[0].Terms)
	}
	if groups[1].Terms[0].Term != "ru" || groups[1].Terms[0].Count != 2 ||
		groups[1].Terms[1].Term != "en" {
		t.Fatalf("language tally = %+v", groups[1].Terms)
	}

	if got := facetsFromResults(nil); len(got) != 0 {
		t.Fatalf("empty rows must yield no groups: %+v", got)
	}
}

func TestFacetGroupFromCountsCapsAndOrders(t *testing.T) {
	counts := map[string]int{}
	for i := range 12 {
		counts[fmt.Sprintf("host%02d.example", i)] = 1
	}
	counts["popular.example"] = 5
	group, ok := facetGroupFromCounts("host", counts)
	if !ok || len(group.Terms) != facetsFromResultsCap {
		t.Fatalf("group = %+v ok=%v", group, ok)
	}
	if group.Terms[0].Term != "popular.example" {
		t.Fatalf("ordering wrong: %+v", group.Terms[0])
	}
}

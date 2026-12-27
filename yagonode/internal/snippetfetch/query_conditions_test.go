package snippetfetch

import (
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func TestPeerConditionsUseVisibleOrFetchedEvidence(t *testing.T) {
	pages := map[string]string{
		"https://example.test/confirmed":        "amber lantern guide",
		"https://example.test/unconfirmed":      "amber distant lantern guide",
		"https://example.test/excluded":         "amber lantern guide blue beacon",
		"https://example.test/visible-excluded": "amber lantern guide",
	}
	for _, tc := range peerConditionCases() {
		t.Run(tc.name, func(t *testing.T) {
			fetcher := &scriptedFetcher{pages: pages}
			search := WithSnippetEnrichment(
				innerSearcher{
					resp: searchcore.Response{Results: tc.rows, TotalResults: len(tc.rows)},
				},
				NewEnricher(fetcher.fetch),
				testTextEvidence,
			)
			req := searchcore.RequestWithParsedQuery(
				searchcore.Request{Query: tc.query, Verify: tc.verify},
			)
			response, err := search.Search(t.Context(), req)
			if err != nil || len(response.Results) != len(tc.want) || fetcher.calls != tc.calls {
				t.Fatalf("results=%#v fetches=%d error=%v", response.Results, fetcher.calls, err)
			}
			for i, url := range tc.want {
				if response.Results[i].URL != url {
					t.Fatalf("results = %#v", response.Results)
				}
			}
			if tc.name == "fetched phrase" &&
				!strings.Contains(response.Results[0].Snippet, "amber lantern") {
				t.Fatalf("snippet = %q", response.Results[0].Snippet)
			}
		})
	}
}

type peerConditionCase struct {
	name   string
	query  string
	verify searchcore.VerifyMode
	rows   []searchcore.Result
	want   []string
	calls  int
}

func peerConditionCases() []peerConditionCase {
	return []peerConditionCase{
		{
			"fetched phrase", `"amber lantern" guide`, searchcore.VerifyIfExist,
			[]searchcore.Result{peerRow("https://example.test/confirmed", "amber guide")},
			[]string{"https://example.test/confirmed"},
			1,
		},
		{
			"fetched phrase absent", `"amber lantern" guide`, searchcore.VerifyIfExist,
			[]searchcore.Result{peerRow("https://example.test/unconfirmed", "amber guide")},
			nil, 1,
		},
		{
			"visible phrase", `"amber lantern" guide`, searchcore.VerifyFalse,
			[]searchcore.Result{peerRow("https://example.test/confirmed", "amber lantern guide")},
			[]string{"https://example.test/confirmed"},
			0,
		},
		{
			"cached page absent", `"amber lantern" guide`, searchcore.VerifyCacheOnly,
			[]searchcore.Result{peerRow("https://example.test/confirmed", "amber guide")},
			nil, 0,
		},
		{
			"visible literal excluded", `amber -C++`, searchcore.VerifyIfExist,
			[]searchcore.Result{peerRow("https://example.test/visible-excluded", "amber c++")},
			nil, 0,
		},
		{
			"unconfirmed without fetch", `"amber lantern" guide`, searchcore.VerifyFalse,
			[]searchcore.Result{peerRow("https://example.test/confirmed", "amber guide")},
			nil, 0,
		},
		{
			"excluded in fetched page",
			`"amber lantern" guide -"blue beacon"`,
			searchcore.VerifyIfExist,
			[]searchcore.Result{peerRow("https://example.test/excluded", "amber guide")},
			nil,
			1,
		},
		{
			"excluded in visible title",
			`amber -"blue beacon"`,
			searchcore.VerifyIfExist,
			[]searchcore.Result{
				peerRow("https://example.test/visible-excluded", "amber blue beacon"),
			},
			nil,
			0,
		},
		{
			"negative absent", `amber -"blue beacon"`, searchcore.VerifyIfExist,
			[]searchcore.Result{peerRow("https://example.test/confirmed", "amber guide")},
			[]string{"https://example.test/confirmed"},
			0,
		},
		{
			"ordinary path unchanged",
			"amber guide",
			searchcore.VerifyIfExist,
			[]searchcore.Result{
				peerRow("https://example.test/confirmed", "amber"),
				peerRow("https://example.test/unconfirmed", "amber guide"),
			},
			[]string{"https://example.test/confirmed", "https://example.test/unconfirmed"},
			1,
		},
	}
}

func TestPeerConditionTotalsCountOnlyProvenRows(t *testing.T) {
	for _, tc := range []struct {
		name       string
		query      string
		response   searchcore.Response
		wantTotal  int
		wantRows   int
		lowerBound bool
	}{
		{
			name:  "unseen peer rows are not proven",
			query: "raspberry pi 4",
			response: searchcore.Response{
				Results:      []searchcore.Result{peerRow("https://example.test/one", "raspberry pi 4")},
				TotalResults: 4,
			},
			wantTotal: 1, wantRows: 1, lowerBound: true,
		},
		{
			name:  "dropped row and unseen peer rows",
			query: `"amber lantern"`,
			response: searchcore.Response{
				Results: []searchcore.Result{
					peerRow("https://example.test/one", "amber lantern"),
					peerRow("https://example.test/two", "amber distant lantern"),
				},
				TotalResults: 4,
			},
			wantTotal: 1, wantRows: 1, lowerBound: true,
		},
		{
			name:  "complete peer window",
			query: `"amber lantern"`,
			response: searchcore.Response{
				Results: []searchcore.Result{
					peerRow("https://example.test/one", "amber lantern"),
					peerRow("https://example.test/two", "amber distant lantern"),
				},
				TotalResults: 2,
			},
			wantTotal: 1, wantRows: 1,
		},
		{
			name:  "local lower bound stays proven",
			query: `"amber lantern"`,
			response: searchcore.Response{
				Results:      []searchcore.Result{{URL: "https://example.test/local", Source: searchcore.SourceLocal}},
				TotalResults: 4,
				Availability: searchcore.ResultAvailability{TotalLowerBound: true},
			},
			wantTotal: 4, wantRows: 1, lowerBound: true,
		},
		{name: "honest empty", query: `"amber lantern"`},
		{
			name:  "ordinary query keeps prior total",
			query: "amber lantern",
			response: searchcore.Response{
				Results:      []searchcore.Result{peerRow("https://example.test/one", "amber lantern")},
				TotalResults: 4,
			},
			wantTotal: 4, wantRows: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := searchcore.RequestWithParsedQuery(
				searchcore.Request{Query: tc.query, Verify: searchcore.VerifyFalse},
			)
			search := WithSnippetEnrichment(innerSearcher{resp: tc.response}, nil, testTextEvidence)
			response, err := search.Search(t.Context(), request)
			if err != nil || len(response.Results) != tc.wantRows ||
				response.TotalResults != tc.wantTotal ||
				response.Availability.TotalLowerBound != tc.lowerBound ||
				len(response.PartialFailures) != 0 {
				t.Fatalf("response = %#v, error = %v", response, err)
			}
		})
	}
}

func TestFederatedPeerConditionsCountOnlyConfirmedRows(t *testing.T) {
	for _, tc := range []struct {
		name       string
		local      searchcore.Response
		remote     searchcore.Response
		wantTotal  int
		wantRows   int
		lowerBound bool
	}{
		{
			name: "unconfirmed peer rows below local bound",
			local: searchcore.Response{
				Results:      []searchcore.Result{{URL: "https://example.test/local", Source: searchcore.SourceLocal}},
				TotalResults: 4, Availability: searchcore.ResultAvailability{TotalLowerBound: true},
			},
			remote: searchcore.Response{
				Results: []searchcore.Result{
					peerRow("https://example.test/one", "amber distant lantern"),
					peerRow("https://example.test/two", "amber distant lantern"),
					peerRow("https://example.test/three", "amber distant lantern"),
					peerRow("https://example.test/four", "amber distant lantern"),
					peerRow("https://example.test/five", "amber distant lantern"),
				}, TotalResults: 5,
			},
			wantTotal: 4, wantRows: 1, lowerBound: true,
		},
		{
			name: "unseen peer row without local lower bound",
			remote: searchcore.Response{
				Results:      []searchcore.Result{peerRow("https://example.test/one", "amber lantern")},
				TotalResults: 2,
			},
			wantTotal: 1, wantRows: 1, lowerBound: true,
		},
		{
			name: "complete matching peer window",
			remote: searchcore.Response{
				Results:      []searchcore.Result{peerRow("https://example.test/one", "amber lantern")},
				TotalResults: 1,
			},
			wantTotal: 1, wantRows: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inner := searchcore.NewFederatedSearcher(
				innerSearcher{resp: tc.local},
				innerSearcher{resp: tc.remote},
			)
			search := WithSnippetEnrichment(inner, nil, testTextEvidence)
			req := searchcore.RequestWithParsedQuery(searchcore.Request{
				Query:  `"amber lantern"`,
				Source: searchcore.SourceGlobal,
				Limit:  10,
				Verify: searchcore.VerifyFalse,
			})
			response, err := search.Search(t.Context(), req)
			if err != nil || len(response.Results) != tc.wantRows ||
				response.TotalResults != tc.wantTotal ||
				response.Availability.TotalLowerBound != tc.lowerBound ||
				len(response.PartialFailures) != 0 {
				t.Fatalf("response = %#v, error = %v", response, err)
			}
		})
	}
}

func TestPeerConditionsUseCachedPageWithoutFetching(t *testing.T) {
	const url = "https://example.test/cached"
	fetcher := &scriptedFetcher{pages: map[string]string{url: "amber lantern guide"}}
	enricher := NewEnricher(fetcher.fetch)
	enricher.cache.put(url, "amber lantern guide")
	search := WithSnippetEnrichment(innerSearcher{resp: searchcore.Response{
		Results: []searchcore.Result{peerRow(url, "amber guide")}, TotalResults: 1,
	}}, enricher, testTextEvidence)
	req := searchcore.RequestWithParsedQuery(searchcore.Request{
		Query: `"amber lantern" guide`, Verify: searchcore.VerifyCacheOnly,
	})
	response, err := search.Search(t.Context(), req)
	if err != nil || len(response.Results) != 1 || fetcher.calls != 0 {
		t.Fatalf("results=%#v fetches=%d error=%v", response.Results, fetcher.calls, err)
	}
}

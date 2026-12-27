package websearch

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func TestSupplementThresholdUsesUniquePrimaryCandidates(t *testing.T) {
	for _, size := range []int{0, 1, 99, 100, 101} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			rows := make([]searchcore.Result, size)
			for ordinal := range rows {
				rows[ordinal] = searchcore.Result{
					URL: fmt.Sprintf(
						"https://primary.example/%d",
						ordinal,
					),
					Title: "Needle reference",
				}
			}
			primary := &stubSearcher{resp: searchcore.Response{Results: rows, TotalResults: 100000}}
			provider := &stubProvider{
				results: []Result{{URL: "https://web.example/new", Title: "Needle reference"}},
			}
			response, err := NewFallbackSearcher(
				primary,
				provider,
				enabled,
			).Search(t.Context(), searchcore.Request{Query: "needle", Limit: 1})
			if err != nil || len(response.Results) != 1 ||
				(provider.calls > 0) != (size < SupplementalCandidateTarget) {
				t.Fatalf("rows=%d calls=%d error=%v", len(response.Results), provider.calls, err)
			}
		})
	}
}

func TestSupplementRejectsDuplicateClusterFilteredAndUnsafeBreadth(t *testing.T) {
	request := searchcore.Request{
		Query:          "needle",
		ExcludeDomains: []string{"blocked.example"},
		SafeSearch:     true,
	}
	response, known := primaryCandidates(request, searchcore.Response{Results: []searchcore.Result{
		{URL: "https://PRIMARY.example:443/item#one", ClusterID: "cluster"},
		{URL: "https://primary.example/item#two"},
		{URL: "https://primary.example/another", ClusterID: "cluster"},
		{URL: "https://blocked.example/item"},
		{URL: "https://unsafe.example/item", SafetyRating: searchcore.SafetyExplicit},
		{URL: "https://second.example/item"},
	}})
	if len(response.Results) != 2 || len(known) != 3 {
		t.Fatalf("candidates=%+v", response.Results)
	}
}

func TestWebFusionKeepsProvenPrimaryConditionsAndLowerBounds(t *testing.T) {
	request := searchcore.RequestWithParsedQuery(
		searchcore.Request{Query: `"amber lantern"`, Limit: 10},
	)
	primary := searchcore.Response{
		TotalResults: 4,
		Availability: searchcore.ResultAvailability{TotalLowerBound: true},
		Results: []searchcore.Result{{
			URL: "https://local.example/one", Title: "Amber guide", Source: searchcore.SourceLocal,
		}},
	}
	kept, _ := primaryCandidates(request, primary)
	if len(kept.Results) != 1 || kept.TotalResults != 4 || !kept.Availability.TotalLowerBound {
		t.Fatalf("primary = %#v", kept)
	}
	web := []searchcore.Result{
		{URL: "https://web.example/two", Title: "amber lantern", Source: searchcore.SourceWeb},
	}
	merged := mergeParallelResults(kept, web, request)
	if len(merged.Results) != 2 || merged.TotalResults != 4 ||
		!merged.Availability.TotalLowerBound {
		t.Fatalf("merged = %#v", merged)
	}
	complete := primary
	complete.TotalResults = 1
	complete.Availability.TotalLowerBound = false
	complete = mergeParallelResults(complete, web, request)
	if complete.TotalResults != 2 || complete.Availability.TotalLowerBound {
		t.Fatalf("complete = %#v", complete)
	}
}

func TestPrimaryCandidatesKeepsFilteredTotalsHonest(t *testing.T) {
	results := []searchcore.Result{
		{URL: "https://a.example/", ClusterID: "cluster"},
		{URL: "https://b.example/", ClusterID: "cluster"},
		{URL: "https://independent.example/"},
	}
	for _, tc := range []struct {
		name       string
		input      searchcore.Response
		wantTotal  int
		lowerBound bool
	}{
		{"complete", searchcore.Response{Results: results, TotalResults: 3}, 2, false},
		{"unseen", searchcore.Response{Results: results, TotalResults: 5}, 2, true},
		{"lower bound", searchcore.Response{Results: results, TotalResults: 4, Availability: searchcore.ResultAvailability{TotalLowerBound: true}}, 2, true},
		{"unchanged lower bound", searchcore.Response{Results: results[:1], TotalResults: 3, Availability: searchcore.ResultAvailability{TotalLowerBound: true}}, 3, true},
		{"unchanged", searchcore.Response{Results: results[:1], TotalResults: 3}, 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response, _ := primaryCandidates(searchcore.Request{}, tc.input)
			if response.TotalResults != tc.wantTotal ||
				response.Availability.TotalLowerBound != tc.lowerBound {
				t.Fatalf(
					"total = %d, lower bound = %t, want %d, %t",
					response.TotalResults,
					response.Availability.TotalLowerBound,
					tc.wantTotal,
					tc.lowerBound,
				)
			}
		})
	}
}

func TestWebSupplementCompletesWhileRecoveryIsBlocked(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	recovery := func(ctx context.Context, _ searchcore.Request, response searchcore.Response) (searchcore.Response, error) {
		close(started)
		<-ctx.Done()
		close(stopped)
		return response, ctx.Err()
	}
	provider := &recoveryBarrierProvider{started: started}
	response, err := NewFallbackSearcher(
		&stubSearcher{},
		provider,
		enabled,
		WithRecovery(recovery),
	).Search(
		t.Context(), searchcore.Request{Query: "needle", Limit: 10},
	)
	if err != nil || len(response.Results) != 1 ||
		response.Results[0].Source != searchcore.SourceWeb {
		t.Fatalf("response=%+v error=%v", response, err)
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("recovery was not canceled")
	}
}

type recoveryBarrierProvider struct{ started <-chan struct{} }

func (p *recoveryBarrierProvider) Search(context.Context, string, int) ([]Result, error) {
	<-p.started
	return []Result{{URL: "https://web.example/new", Title: "Needle reference"}}, nil
}

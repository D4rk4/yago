package searchlocal

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
)

type candidateIndex struct {
	strict    searchindex.SearchResultSet
	relaxed   searchindex.SearchResultSet
	strictErr error
	relaxErr  error
	requests  []searchindex.SearchRequest
}

type deferredEvidenceCandidateIndex struct {
	candidateIndex
	evidenceCalls int
	evidenceReq   searchindex.SearchRequest
	evidenceInput []searchindex.SearchResult
}

type searchOnlyCandidateIndex struct {
	searches int
	set      searchindex.SearchResultSet
}

func (d *deferredEvidenceCandidateIndex) SearchEvidence(
	_ context.Context,
	req searchindex.SearchRequest,
	results []searchindex.SearchResult,
) ([]searchindex.SearchResult, error) {
	d.evidenceCalls++
	d.evidenceReq = req
	d.evidenceInput = append([]searchindex.SearchResult(nil), results...)
	for index := range results {
		results[index].Snippet = "matched evidence"
		results[index].EvidenceReady = true
	}

	return results, nil
}

func (c *candidateIndex) SearchEvidence(
	_ context.Context,
	_ searchindex.SearchRequest,
	results []searchindex.SearchResult,
) ([]searchindex.SearchResult, error) {
	for index := range results {
		results[index].EvidenceReady = true
	}

	return results, nil
}

func (c *candidateIndex) Index(context.Context, documentstore.Document) error { return nil }
func (c *candidateIndex) Delete(context.Context, string) error                { return nil }
func (c *candidateIndex) Stats(context.Context) (searchindex.IndexStats, error) {
	return searchindex.IndexStats{}, nil
}

func (s *searchOnlyCandidateIndex) Index(context.Context, documentstore.Document) error {
	return nil
}

func (s *searchOnlyCandidateIndex) Delete(context.Context, string) error { return nil }

func (s *searchOnlyCandidateIndex) Stats(
	context.Context,
) (searchindex.IndexStats, error) {
	return searchindex.IndexStats{}, nil
}

func (s *searchOnlyCandidateIndex) Search(
	context.Context,
	searchindex.SearchRequest,
) (searchindex.SearchResultSet, error) {
	s.searches++

	return s.set, nil
}

func (c *candidateIndex) Search(
	_ context.Context,
	req searchindex.SearchRequest,
) (searchindex.SearchResultSet, error) {
	c.requests = append(c.requests, req)
	if req.Relaxed || req.MinimumTermMatches > 0 {
		return c.relaxed, c.relaxErr
	}

	return c.strict, c.strictErr
}

func TestLocalSearchMarksPartialTotalsAndKeepsHonestEmpty(t *testing.T) {
	for _, tc := range []struct {
		name     string
		set      searchindex.SearchResultSet
		failures int
	}{
		{"partial rows", searchindex.SearchResultSet{Results: []searchindex.SearchResult{{URL: "https://example.test/"}}, Total: 1, Partial: true}, 1},
		{"partial empty", searchindex.SearchResultSet{Partial: true}, 1},
		{"complete empty", searchindex.SearchResultSet{}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			index := &searchOnlyCandidateIndex{set: tc.set}
			response, err := NewSearcher(
				index,
			).Search(t.Context(), searchcore.Request{Query: "amber", Terms: []string{"amber"}, Limit: 5})
			if err != nil || len(response.PartialFailures) != tc.failures ||
				response.TotalResults != tc.set.Total ||
				len(response.Results) != len(tc.set.Results) ||
				tc.failures > 0 && response.Availability.Exhausted {
				t.Fatalf("response = %#v, error = %v", response, err)
			}
			for _, failure := range response.PartialFailures {
				if failure.Diagnostic.Cause != searchcore.FailureCauseBudget {
					t.Fatalf("scan budget cause = %v", failure.Diagnostic.Cause)
				}
			}
		})
	}
}

func TestLocalSearchPreservesLowerBoundTotals(t *testing.T) {
	for _, tc := range []struct {
		name       string
		lowerBound bool
	}{
		{"lookahead", true},
		{"exact", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			index := &searchOnlyCandidateIndex{set: searchindex.SearchResultSet{
				Results: []searchindex.SearchResult{{URL: "https://example.test/"}},
				Total:   2, TotalLowerBound: tc.lowerBound,
			}}
			response, err := NewSearcher(
				index,
			).Search(t.Context(), searchcore.Request{Query: "amber", Terms: []string{"amber"}, Limit: 1})
			if err != nil || response.Availability.TotalLowerBound != tc.lowerBound ||
				len(response.PartialFailures) != 0 {
				t.Fatalf("response = %#v, error = %v", response, err)
			}
		})
	}
}

func TestSearchCandidatesKeepsEvidenceForPartialBranches(t *testing.T) {
	for _, tc := range []struct {
		name    string
		strict  searchindex.SearchResultSet
		relaxed searchindex.SearchResultSet
		want    []string
	}{
		{"strict", searchindex.SearchResultSet{Results: []searchindex.SearchResult{{DocumentID: "strict"}}, Total: 1, Partial: true}, searchindex.SearchResultSet{}, []string{"strict"}},
		{"relaxed", searchindex.SearchResultSet{Results: []searchindex.SearchResult{{DocumentID: "strict"}}, Total: 1}, searchindex.SearchResultSet{Results: []searchindex.SearchResult{{DocumentID: "relaxed"}}, Total: 1, Partial: true}, []string{"strict", "relaxed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			index := &deferredEvidenceCandidateIndex{
				candidateIndex: candidateIndex{strict: tc.strict, relaxed: tc.relaxed},
			}
			set, err := (localSearcher{index: index}).searchCandidates(
				t.Context(),
				searchindex.SearchRequest{
					Query:      "alpha beta gamma",
					Terms:      []string{"alpha", "beta", "gamma"},
					MaxResults: 4,
				},
			)
			if !errors.Is(err, searchindex.ErrCompleteSearchBudgetExceeded) || !set.Partial ||
				(tc.name == "relaxed" && (!set.TotalLowerBound || set.Total != len(tc.want))) ||
				index.evidenceCalls != 1 {
				t.Fatalf(
					"set = %#v, error = %v, evidence calls = %d",
					set,
					err,
					index.evidenceCalls,
				)
			}
			if len(set.Results) != len(tc.want) {
				t.Fatalf("results = %#v", set.Results)
			}
			for i, want := range tc.want {
				if set.Results[i].DocumentID != want || !set.Results[i].EvidenceReady {
					t.Fatalf("results = %#v", set.Results)
				}
			}
		})
	}
}

func TestSearchCandidatesPreservesFacetRequestForStrictEvidence(t *testing.T) {
	for _, tc := range []struct {
		name       string
		terms      []string
		partial    bool
		wantFacets bool
		wantError  error
	}{
		{"partial strict", []string{"amber", "blue", "green"}, true, true, searchindex.ErrCompleteSearchBudgetExceeded},
		{"complete strict", []string{"amber", "blue"}, false, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			index := &deferredEvidenceCandidateIndex{candidateIndex: candidateIndex{
				strict: searchindex.SearchResultSet{
					Results: []searchindex.SearchResult{{DocumentID: "strict"}},
					Partial: tc.partial,
				},
			}}
			set, err := (localSearcher{index: index}).searchCandidates(
				t.Context(),
				searchindex.SearchRequest{
					Terms: tc.terms, MaxResults: 1, WithFacets: true,
				},
			)
			if !errors.Is(err, tc.wantError) || len(set.Results) != 1 || index.evidenceCalls != 1 ||
				index.evidenceReq.WithFacets != tc.wantFacets || index.evidenceReq.CandidateOnly {
				t.Fatalf("results=%d evidence calls=%d facets=%t candidate only=%t error=%v",
					len(set.Results), index.evidenceCalls, index.evidenceReq.WithFacets,
					index.evidenceReq.CandidateOnly, err)
			}
		})
	}
}

func TestSearchCandidatesFusesStrictAndRelaxedBranches(t *testing.T) {
	strictOnly := searchindex.SearchResult{
		DocumentID: "strict", URL: "https://example.org/strict", Score: 8,
	}
	sharedStrict := searchindex.SearchResult{
		DocumentID: "shared", URL: "https://example.org/shared", Score: 7,
	}
	sharedRelaxed := sharedStrict
	sharedRelaxed.Score = 6
	relaxedOnly := searchindex.SearchResult{
		URL: "https://example.org/relaxed", Score: 5,
	}
	facets := []searchindex.FacetGroup{
		{Name: "host", Terms: []searchindex.FacetTerm{{Term: "example.org", Count: 3}}},
		{Name: "protocol", Terms: []searchindex.FacetTerm{{Term: "https", Count: 3}}},
	}
	index := &candidateIndex{
		strict: searchindex.SearchResultSet{
			Results: []searchindex.SearchResult{strictOnly, sharedStrict, strictOnly}, Total: 2,
		},
		relaxed: searchindex.SearchResultSet{
			Results: []searchindex.SearchResult{
				sharedRelaxed,
				relaxedOnly,
			},
			Total: 2,
		},
	}
	set, err := (localSearcher{index: index}).searchCandidates(
		t.Context(),
		searchindex.SearchRequest{
			Query: "alpha beta gamma",
			Terms: []string{"alpha", "beta", "gamma"}, MaxResults: 3, WithFacets: true,
		},
	)
	if err != nil {
		t.Fatalf("searchCandidates: %v", err)
	}
	if len(index.requests) != 2 || !index.requests[0].WithFacets ||
		index.requests[0].MaxResults != 3 || index.requests[1].MaxResults != 3 ||
		index.requests[1].MinimumTermMatches != 2 || !index.requests[1].Relaxed ||
		index.requests[1].WithFacets {
		t.Fatalf("requests = %#v", index.requests)
	}
	if set.Total != 3 || set.TotalLowerBound || !reflect.DeepEqual(set.Facets, facets) ||
		len(set.Results) != 3 {
		t.Fatalf("set = %#v", set)
	}
	wantScore := 1.0 / float64(62)
	wantScore += 1.0 / float64(61)
	if set.Results[0].DocumentID != "shared" || set.Results[0].StrictRank != 2 ||
		set.Results[0].RelaxedRank != 1 || set.Results[0].StrictScore != 7 ||
		set.Results[0].RelaxedScore != 6 || set.Results[0].Score != wantScore {
		t.Fatalf("shared result = %#v", set.Results[0])
	}
}

func TestSearchCandidatesDefersEvidenceUntilAfterFusion(t *testing.T) {
	index := &deferredEvidenceCandidateIndex{candidateIndex: candidateIndex{
		strict: searchindex.SearchResultSet{Results: []searchindex.SearchResult{
			{DocumentID: "shared", Score: 4},
			{DocumentID: "strict", Score: 3},
		}},
		relaxed: searchindex.SearchResultSet{Results: []searchindex.SearchResult{
			{DocumentID: "shared", Score: 2},
			{DocumentID: "relaxed", Score: 1},
		}},
	}}
	set, err := (localSearcher{index: index}).searchCandidates(
		t.Context(),
		searchindex.SearchRequest{
			Query: "alpha beta gamma",
			Terms: []string{"alpha", "beta", "gamma"}, MaxResults: 3,
		},
	)
	if err != nil {
		t.Fatalf("searchCandidates: %v", err)
	}
	if len(index.requests) != 2 || !index.requests[0].CandidateOnly ||
		!index.requests[1].CandidateOnly {
		t.Fatalf("candidate requests = %#v", index.requests)
	}
	if index.evidenceCalls != 1 || index.evidenceReq.CandidateOnly ||
		index.evidenceReq.MinimumTermMatches != 2 ||
		!index.evidenceReq.Relaxed ||
		len(index.evidenceInput) != 3 {
		t.Fatalf(
			"evidence calls=%d req=%#v input=%#v",
			index.evidenceCalls,
			index.evidenceReq,
			index.evidenceInput,
		)
	}
	if len(set.Results) != 3 || set.Results[0].Snippet != "matched evidence" {
		t.Fatalf("results = %#v", set.Results)
	}
}

func TestSearchCandidatesPrioritizesStrictCoverageAtLimit(t *testing.T) {
	strict := searchindex.SearchResult{DocumentID: "b", Score: 1}
	relaxed := searchindex.SearchResult{DocumentID: "a", Score: 1}
	set := fuseCandidateSets(
		searchindex.SearchResultSet{Results: []searchindex.SearchResult{strict}},
		searchindex.SearchResultSet{Results: []searchindex.SearchResult{relaxed}},
		1,
	)
	if len(set.Results) != 1 || set.Results[0].DocumentID != "b" || set.Total != 1 {
		t.Fatalf("set = %#v", set)
	}
}

func TestSearchCandidatesKeepsTwoTermRetrievalConjunctive(t *testing.T) {
	index := &candidateIndex{
		strict: searchindex.SearchResultSet{},
		relaxed: searchindex.SearchResultSet{Results: []searchindex.SearchResult{{
			DocumentID: "one-term-noise",
		}}},
	}
	set, err := (localSearcher{index: index}).searchCandidates(
		t.Context(),
		searchindex.SearchRequest{
			Query: "alpha beta", Terms: []string{"alpha", "beta"}, MaxResults: 10,
		},
	)
	if err != nil {
		t.Fatalf("searchCandidates: %v", err)
	}
	if len(index.requests) != 1 || len(set.Results) != 0 {
		t.Fatalf("requests = %#v, results = %#v", index.requests, set.Results)
	}
}

func TestSearchCandidatesDisablesRelaxationWithoutEvidenceSource(t *testing.T) {
	index := &searchOnlyCandidateIndex{set: searchindex.SearchResultSet{
		Results: []searchindex.SearchResult{{DocumentID: "strict"}},
	}}
	set, err := (localSearcher{index: index}).searchCandidates(
		t.Context(),
		searchindex.SearchRequest{
			Query:      "alpha beta gamma",
			Terms:      []string{"alpha", "beta", "gamma"},
			MaxResults: 1,
		},
	)
	if err != nil {
		t.Fatalf("searchCandidates: %v", err)
	}
	if index.searches != 1 || len(set.Results) != 1 || set.Results[0].DocumentID != "strict" {
		t.Fatalf("searches=%d results=%#v", index.searches, set.Results)
	}
}

func TestValidatedCandidateEvidenceRejectsUnreadyRelaxedRows(t *testing.T) {
	results := validatedCandidateEvidence(
		[]searchindex.SearchResult{
			{DocumentID: "strict", StrictRank: 1},
			{DocumentID: "ready", RelaxedRank: 1, EvidenceReady: true},
			{DocumentID: "unready", RelaxedRank: 2},
		},
		searchindex.SearchRequest{Relaxed: true},
	)
	if len(results) != 2 || results[0].DocumentID != "strict" ||
		results[1].DocumentID != "ready" {
		t.Fatalf("results = %#v", results)
	}
}

func TestSearchCandidatesDerivesRelaxationFromRawRequirements(t *testing.T) {
	if got := relaxedMinimumTermMatches(searchindex.SearchRequest{
		Terms: []string{"alpha", "beta", "for", "gamma"},
	}); got != 3 {
		t.Fatalf("raw requirement minimum = %d", got)
	}
	if got := relaxedMinimumTermMatches(searchindex.SearchRequest{
		Terms: []string{"alpha", "for", "beta"},
	}); got != 2 {
		t.Fatalf("three-requirement minimum = %d", got)
	}
	if got := relaxedMinimumTermMatches(searchindex.SearchRequest{
		Terms: []string{"the", "for", "and"},
	}); got != 2 {
		t.Fatalf("all-stopword minimum = %d", got)
	}
}

func TestSearchCandidatesSkipsRelaxedIneligibleRequests(t *testing.T) {
	requests := []searchindex.SearchRequest{
		{Query: "one"},
		{Terms: []string{"same", "same"}},
		{Terms: []string{"one", "two"}},
		{Terms: []string{"one", "two"}, Fuzzy: true},
		{Terms: []string{"one", "two"}, Near: true},
		{Terms: []string{"one", "two"}, Relaxed: true},
		{Terms: []string{"one", "two"}, MinimumTermMatches: 1},
	}
	for _, req := range requests {
		index := &candidateIndex{}
		if _, err := (localSearcher{index: index}).searchCandidates(t.Context(), req); err != nil {
			t.Fatalf("searchCandidates(%#v): %v", req, err)
		}
		if len(index.requests) != 1 {
			t.Fatalf("requests for %#v = %#v", req, index.requests)
		}
	}
	if got := relaxedMinimumTermMatches(searchindex.SearchRequest{
		Terms: []string{"one", "two", "three", "four", "five"},
	}); got != 3 {
		t.Fatalf("five-term minimum = %d", got)
	}
}

func TestSearchCandidatesReturnsBranchErrors(t *testing.T) {
	sentinel := errors.New("down")
	index := &candidateIndex{strictErr: sentinel}
	_, err := (localSearcher{index: index}).searchCandidates(t.Context(), searchindex.SearchRequest{
		Terms: []string{"one", "two"},
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("strict error = %v", err)
	}
	index = &candidateIndex{relaxErr: sentinel}
	_, err = (localSearcher{index: index}).searchCandidates(t.Context(), searchindex.SearchRequest{
		Terms: []string{"one", "two", "three"},
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("relaxed error = %v", err)
	}
}

func TestCandidateIdentityFallsBackToURL(t *testing.T) {
	if got := candidateIdentity(
		searchindex.SearchResult{URL: "https://example.org/"},
	); got != "url:https://example.org/" {
		t.Fatalf("identity = %q", got)
	}
}

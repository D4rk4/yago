package searchlocal

import (
	"context"
	"errors"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
)

func TestCandidateFailureCauseNamesOnlyTheScanBudget(t *testing.T) {
	storage := errors.New("evidence storage")
	index := &failingCandidateEvidenceIndex{
		candidateIndex: candidateIndex{strict: searchindex.SearchResultSet{
			Results: []searchindex.SearchResult{{DocumentID: "strict"}}, Total: 1, Partial: true,
		}},
		err: storage,
	}
	_, err := (localSearcher{index: index}).searchCandidates(
		t.Context(), searchindex.SearchRequest{Terms: []string{"amber"}, MaxResults: 4},
	)
	if !errors.Is(err, storage) ||
		candidateFailureCause(err) != searchcore.FailureCauseBackend {
		t.Fatalf("evidence failure = %v, cause = %v", err, candidateFailureCause(err))
	}
	for _, tc := range []struct {
		err  error
		want searchcore.FailureCause
	}{
		{searchindex.ErrCompleteSearchBudgetExceeded, searchcore.FailureCauseBudget},
		{context.DeadlineExceeded, searchcore.FailureCauseDeadline},
		{context.Canceled, searchcore.FailureCauseCanceled},
	} {
		if got := candidateFailureCause(tc.err); got != tc.want {
			t.Fatalf("cause of %v = %v, want %v", tc.err, got, tc.want)
		}
	}
}

func TestLocalSearchSeparatesTheTimeLimitFromTheHitWindow(t *testing.T) {
	complete := searchindex.SearchResultSet{}
	for _, tc := range []struct {
		name    string
		strict  searchindex.SearchResultSet
		relaxed searchindex.SearchResultSet
		want    searchcore.FailureCause
	}{
		{
			"strict time limit",
			searchindex.SearchResultSet{Partial: true, OutOfTime: true},
			complete,
			searchcore.FailureCauseDeadline,
		},
		{
			"strict hit window",
			searchindex.SearchResultSet{Partial: true},
			complete,
			searchcore.FailureCauseBudget,
		},
		{
			"relaxed time limit",
			complete,
			searchindex.SearchResultSet{Partial: true, OutOfTime: true},
			searchcore.FailureCauseDeadline,
		},
		{
			"relaxed hit window",
			complete,
			searchindex.SearchResultSet{Partial: true},
			searchcore.FailureCauseBudget,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			index := &deferredEvidenceCandidateIndex{
				candidateIndex: candidateIndex{strict: tc.strict, relaxed: tc.relaxed},
			}
			response, err := NewSearcher(index).Search(t.Context(), searchcore.Request{
				Query: "amber blue green", Terms: []string{"amber", "blue", "green"}, Limit: 4,
			})
			if err != nil || len(response.PartialFailures) != 1 ||
				response.PartialFailures[0].Source != searchcore.PartialFailureSourceLocalSearch ||
				response.PartialFailures[0].Diagnostic.Cause != tc.want {
				t.Fatalf("response = %+v, error = %v", response, err)
			}
		})
	}
}

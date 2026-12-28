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

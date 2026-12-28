package yagonode

import (
	"context"
	"errors"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
	"github.com/D4rk4/yago/yagonode/internal/searchlocal"
)

type budgetedScanIndex struct {
	searchindex.SearchIndex
	set searchindex.SearchResultSet
	err error
}

func (i budgetedScanIndex) Search(
	_ context.Context,
	req searchindex.SearchRequest,
) (searchindex.SearchResultSet, error) {
	if !req.Fuzzy {
		return searchindex.SearchResultSet{}, nil
	}

	return i.set, i.err
}

func TestFuzzyRecoveryNamesAnIncompleteScanAsItsDeadline(t *testing.T) {
	for _, tc := range []struct {
		name   string
		index  budgetedScanIndex
		source string
		cause  searchcore.FailureCause
	}{
		{
			"scan time limit",
			budgetedScanIndex{set: searchindex.SearchResultSet{
				Partial: true, OutOfTime: true, TotalLowerBound: true,
			}},
			searchcore.PartialFailureSourceFuzzyStage, searchcore.FailureCauseDeadline,
		},
		{
			"scan hit window",
			budgetedScanIndex{set: searchindex.SearchResultSet{Partial: true, TotalLowerBound: true}},
			searchcore.PartialFailureSourceLocalSearch, searchcore.FailureCauseBudget,
		},
		{
			"storage failure",
			budgetedScanIndex{err: errors.New("disk")},
			searchcore.PartialFailureSourceFuzzyStage, searchcore.FailureCauseBackend,
		},
		{"complete empty scan", budgetedScanIndex{}, "", searchcore.FailureCauseUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local := searchlocal.NewSearcher(tc.index)
			response, err := withZeroResultRecovery(local, local, nil).Search(
				t.Context(),
				searchcore.Request{Query: "amber", Terms: []string{"amber"}, Limit: 10},
			)
			if err != nil || len(response.Results) != 0 {
				t.Fatalf("response = %#v, error = %v", response, err)
			}
			if tc.source == "" {
				if len(response.PartialFailures) != 0 {
					t.Fatalf("failures = %+v", response.PartialFailures)
				}

				return
			}
			if len(response.PartialFailures) != 1 ||
				response.PartialFailures[0].Source != tc.source ||
				response.PartialFailures[0].Diagnostic.Stage !=
					searchcore.FailureStageForSource(tc.source) ||
				response.PartialFailures[0].Diagnostic.Cause != tc.cause {
				t.Fatalf("failures = %+v", response.PartialFailures)
			}
		})
	}
}

func TestRecoveryStageKeepsFailuresOfOtherSources(t *testing.T) {
	other := searchcore.PartialFailure{
		Source: searchcore.PartialFailureSourceLocalEvidence,
		Reason: "evidence failed",
		Diagnostic: searchcore.PartialFailureDiagnostic{
			Stage: searchcore.FailureStageLocalEvidence,
			Cause: searchcore.FailureCauseBackend,
		},
	}
	storage := searchcore.PartialFailure{
		Source: searchcore.PartialFailureSourceLocalSearch,
		Reason: "local search incomplete",
		Diagnostic: searchcore.PartialFailureDiagnostic{
			Stage: searchcore.FailureStageLocalSearch,
			Cause: searchcore.FailureCauseBackend,
		},
	}
	window := storage
	window.Diagnostic.Cause = searchcore.FailureCauseBudget
	scan := storage
	scan.Diagnostic.Cause = searchcore.FailureCauseDeadline
	response := recoverySearchOutcomeResult(
		t.Context(), searchcore.Request{}, localExactRecoveryProfile,
		recoverySearchOutcome{response: searchcore.Response{
			Results:         []searchcore.Result{{URL: "https://example.test/"}},
			PartialFailures: []searchcore.PartialFailure{other, storage, window, scan},
		}},
	)
	if len(response.Results) != 1 || len(response.PartialFailures) != 4 ||
		response.PartialFailures[0] != other || response.PartialFailures[1] != storage ||
		response.PartialFailures[2] != window ||
		response.PartialFailures[3] != (searchcore.PartialFailure{
			Source: searchcore.PartialFailureSourceLocalExactStage,
			Reason: localExactRecoveryTimeoutFailure,
			Diagnostic: searchcore.PartialFailureDiagnostic{
				Stage: searchcore.FailureStageLocalExactSearch,
				Cause: searchcore.FailureCauseDeadline,
			},
		}) {
		t.Fatalf("response = %#v", response)
	}
}

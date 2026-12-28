package yagonode

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/searchindex"
	"github.com/D4rk4/yago/yagonode/internal/searchlocal"
	"github.com/D4rk4/yago/yagonode/internal/tavilyapi"
)

func TestAgentSearchAnswersWhenOnlyTheFuzzyScanRunsOutOfTime(t *testing.T) {
	for _, tc := range []struct {
		name   string
		index  budgetedScanIndex
		status int
	}{
		{
			"fuzzy scan time limit",
			budgetedScanIndex{set: searchindex.SearchResultSet{
				Partial: true, OutOfTime: true, TotalLowerBound: true,
			}},
			http.StatusOK,
		},
		{
			"fuzzy scan hit window",
			budgetedScanIndex{set: searchindex.SearchResultSet{Partial: true, TotalLowerBound: true}},
			http.StatusConflict,
		},
		{
			"fuzzy storage failure",
			budgetedScanIndex{err: errors.New("disk")},
			http.StatusConflict,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local := searchlocal.NewSearcher(tc.index)
			endpoint := tavilyapi.NewSearchEndpointWithAccess(
				withZeroResultRecovery(local, local, nil),
				nil,
				tavilyapi.SearchAccessPolicy{BearerToken: "scan-budget-key"},
			)
			request := httptest.NewRequestWithContext(
				t.Context(), http.MethodPost, tavilyapi.PathSearch,
				strings.NewReader(`{"query":"amber"}`),
			)
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Authorization", "Bearer scan-budget-key")
			recorder := httptest.NewRecorder()
			endpoint.ServeHTTP(recorder, request)
			if recorder.Code != tc.status {
				t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
			}
			if tc.status == http.StatusOK &&
				!strings.Contains(recorder.Body.String(), `"results":[]`) {
				t.Fatalf("body = %s", recorder.Body.String())
			}
		})
	}
}

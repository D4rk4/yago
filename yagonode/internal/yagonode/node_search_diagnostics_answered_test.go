package yagonode

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/tavilyapi"
)

func TestSearchDiagnosticsLogWhetherALostPeerAnswered(t *testing.T) {
	for _, test := range []struct {
		name     string
		answered bool
		status   int
	}{
		{name: "answered peer", answered: true, status: http.StatusOK},
		{name: "silent peer", answered: false, status: http.StatusConflict},
	} {
		t.Run(test.name, func(t *testing.T) {
			var output concurrentLogCapture
			previousLogger := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
			t.Cleanup(func() { slog.SetDefault(previousLogger) })

			search := withSearchExecutionDiagnostics(searchDiagnosticFixture{
				response: searchcore.Response{PartialFailures: []searchcore.PartialFailure{{
					Source: "synthetic-peer",
					Diagnostic: searchcore.PartialFailureDiagnostic{
						Stage:          searchcore.FailureStageRemotePeer,
						Cause:          searchcore.FailureCauseDeadline,
						SourceAnswered: test.answered,
					},
				}}},
			})
			request := httptest.NewRequestWithContext(
				t.Context(),
				http.MethodPost,
				tavilyapi.PathSearch,
				strings.NewReader(`{"query":"topic"}`),
			)
			request.Header.Set("Authorization", "Bearer synthetic-token")
			recorder := httptest.NewRecorder()
			tavilyapi.NewSearchEndpointWithAccess(
				search,
				nil,
				tavilyapi.SearchAccessPolicy{BearerToken: "synthetic-token"},
			).ServeHTTP(recorder, request)

			if recorder.Code != test.status {
				t.Fatalf("status = %d, want %d", recorder.Code, test.status)
			}
			line, _, _ := strings.Cut(output.String(), "\n")
			event := decodeDiagnosticLog(t, line)
			counts, ok := event["failureCounts"].([]any)
			if event["msg"] != searchExecutionDiagnosticMessage || !ok || len(counts) != 1 {
				t.Fatalf("diagnostic event = %#v", event)
			}
			count, ok := counts[0].(map[string]any)
			if !ok || count["sourceAnswered"] != test.answered {
				t.Fatalf("failure count = %#v, want sourceAnswered %t", counts[0], test.answered)
			}
		})
	}
}

package websearch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/tracectx"
)

func TestEngineOutcomeUsesStatusAndPageStructure(t *testing.T) {
	const challenge = `<form><input name="captcha" value="PRIVATE_INPUT"></form>`
	for _, test := range []struct {
		status  int
		page    string
		outcome string
	}{
		{202, listFixture, "http_accepted"},
		{202, `<form id="challenge-form"></form>`, "challenge"},
		{200, `<p id="challenge-form">captcha</p>`, "no_results"},
		{403, listFixture, "access_denied"},
		{429, "", "rate_limited"},
		{503, "", "server_error"},
		{404, "", "http_status"},
		{200, challenge, "challenge"},
		{200, `<form id="challenge-form"></form>`, "challenge"},
		{200, `<form><input name="q" value="captcha"></form>`, "no_results"},
		{200, `<p>Captcha</p>`, "no_results"},
		{200, listFixture + challenge, "answered"},
	} {
		t.Run(test.outcome, func(t *testing.T) {
			provider := circuitTestProvider(func(*http.Request) (*http.Response, error) {
				response := htmlResponse(test.status, test.page+"PRIVATE_PAGE")
				response.Header.Set("Retry-After", "PRIVATE_DELAY")
				return response, nil
			})
			provider.accept = func(string, []Result) []Result { return nil }
			failure := "unavailable"
			if test.outcome == "answered" {
				failure = "none"
			}
			err := checkEngineLog(t, provider, test.status, test.outcome, failure)
			if test.outcome == "answered" {
				if err != nil {
					t.Fatalf("filtered answer: %v", err)
				}
			} else if !errors.Is(err, errWebSearchEnginesUnavailable) {
				t.Fatalf("refusal: %v", err)
			}
		})
	}
}

func TestEngineOutcomeDistinguishesFailedOperations(t *testing.T) {
	for _, test := range []struct {
		status  int
		outcome string
		failure string
		err     error
	}{
		{0, "transport_error", "backend", errors.New("PRIVATE_TRANSPORT")},
		{0, "transport_error", "deadline", context.DeadlineExceeded},
		{0, "transport_error", "canceled", context.Canceled},
		{200, "read_error", "backend", nil},
		{200, "parse_error", "backend", nil},
	} {
		t.Run(test.outcome+"/"+test.failure, func(t *testing.T) {
			provider := circuitTestProvider(func(*http.Request) (*http.Response, error) {
				if test.err != nil {
					return nil, test.err
				}
				if test.outcome == "read_error" {
					return &http.Response{StatusCode: test.status, Body: errReadCloser{}}, nil
				}
				return htmlResponse(test.status, deepNestedHTML()), nil
			})
			err := checkEngineLog(t, provider, test.status, test.outcome, test.failure)
			if err == nil || errors.Is(err, errWebSearchEnginesUnavailable) {
				t.Fatalf("operation error = %v", err)
			}
		})
	}
}

func checkEngineLog(
	t *testing.T,
	provider *DDGSProvider,
	status int,
	outcome, failure string,
) error {
	t.Helper()
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(
		slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug})),
	)
	t.Cleanup(func() { slog.SetDefault(previous) })
	ctx, _ := tracectx.StartServerSpan(t.Context(), "")
	span, _ := tracectx.ServerSpanIDFromContext(ctx)
	rows, err := provider.Search(ctx, "PRIVATE_QUERY", 1)
	if len(rows) != 0 {
		t.Fatalf("unexpected rows = %v", rows)
	}
	logged := output.String()
	assertWebSearchLogOmits(t, logged, "PRIVATE_", "?q=", "https://")
	assertWebSearchLogMessagesUseServerSpan(t, logged, span, msgWebSearchEngineAttempt)
	var record map[string]any
	if decodeErr := json.NewDecoder(&output).Decode(&record); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	if record["status"] != float64(status) || record["outcome"] != outcome ||
		record["failure"] != failure || record["rateLimited"] != (status == http.StatusTooManyRequests) {
		t.Fatalf("engine diagnostic = %v", record)
	}
	return err
}

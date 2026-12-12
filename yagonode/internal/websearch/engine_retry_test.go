package websearch

import (
	"net/http"
	"testing"
	"time"
)

func TestEngineRetryHonorsLaterOfLocalPauseAndRetryAfter(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		header string
		wait   time.Duration
	}{
		{"seconds", 429, " 1200 ", 20 * time.Minute},
		{"date", 503, "Sat, 01 Jan 2000 00:02:00 GMT", 2 * time.Minute},
		{"expired", 503, "Fri, 31 Dec 1999 23:59:59 GMT", 30 * time.Second},
		{"shorter", 429, "5", 30 * time.Second},
		{"invalid", 429, "-80", 30 * time.Second},
		{"signed", 429, "+80", 30 * time.Second},
		{"fraction", 429, "60.5", 30 * time.Second},
		{"missing", 503, "", 30 * time.Second},
		{"large", 429, "18446744073709551615", time.Duration(1<<63 - 1)},
	} {
		t.Run(test.name, func(t *testing.T) {
			checkEngineRetry(t, test.status, test.header, test.wait)
		})
	}
}

func checkEngineRetry(t *testing.T, status int, header string, wait time.Duration) {
	t.Helper()
	calls := 0
	provider := circuitTestProvider(func(*http.Request) (*http.Response, error) {
		calls++
		switch calls {
		case 1:
			response := htmlResponse(status, "")
			response.Header.Set("Retry-After", header)
			return response, nil
		case 2:
			return htmlResponse(http.StatusForbidden, ""), nil
		}
		return htmlResponse(http.StatusOK, listFixture), nil
	})
	now := time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)
	provider.now = func() time.Time { return now }
	requireEngineUnavailable(t, provider)
	now = now.Add(wait - time.Nanosecond)
	requireEngineUnavailable(t, provider)
	if calls != 1 {
		t.Fatalf("early retry before %v", wait)
	}
	now = now.Add(time.Nanosecond)
	requireEngineUnavailable(t, provider)
	if calls != 2 {
		t.Fatalf("no retry at %v", wait)
	}
	now = now.Add(time.Minute)
	if rows, err := provider.Search(t.Context(), "next", 1); err != nil || len(rows) != 1 {
		t.Fatalf("next local pause: rows = %v, error = %v", rows, err)
	}
}

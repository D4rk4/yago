package tavilyapi

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSearchEndpointClosesTheConnectionOfAnOversizedBodyOnly(t *testing.T) {
	server := httptest.NewServer(NewSearchEndpointWithAccess(
		&fakeSearcher{}, nil, SearchAccessPolicy{BearerToken: searchTestKey},
	))
	defer server.Close()
	for _, test := range []struct {
		name   string
		body   string
		status int
		closed bool
	}{
		{
			name:   "oversized",
			body:   strings.Repeat(" ", int(maximumJSONRequestBodyBytes)+1),
			status: http.StatusRequestEntityTooLarge,
			closed: true,
		},
		{name: "within the limit", body: `{`, status: http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
				server.URL+PathSearch, io.NopCloser(strings.NewReader(test.body)))
			if err != nil {
				t.Fatalf("request: %v", err)
			}
			req.Header.Set("Authorization", "Bearer "+searchTestKey)
			resp, err := server.Client().Do(req)
			if err != nil {
				t.Fatalf("do: %v", err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != test.status || resp.Close != test.closed {
				t.Fatalf("status = %d close = %t", resp.StatusCode, resp.Close)
			}
		})
	}
}

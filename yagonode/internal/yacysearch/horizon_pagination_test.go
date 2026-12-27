package yacysearch

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func TestHTMLNextPageRespectsSessionHorizon(t *testing.T) {
	for _, test := range []struct {
		name       string
		lowerBound bool
		offset     int
		wantNext   bool
		wantRow    bool
	}{
		{"open before horizon", true, 480, true, true},
		{"open at horizon", true, 490, false, true},
		{"open beyond horizon", true, 500, false, false},
		{"exact before horizon", false, 480, true, true},
		{"exact at horizon", false, 490, false, true},
		{"exact beyond horizon", false, 500, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var results []searchcore.Result
			if test.wantRow {
				results = make([]searchcore.Result, 10)
				for index := range results {
					results[index] = searchcore.Result{
						URL:   fmt.Sprintf("https://example.test/%03d", test.offset+index),
						Title: "synthetic result",
					}
				}
			}
			endpoint := htmlEndpoint{
				search: &fakeSearch{response: searchcore.Response{
					TotalResults: 500, Results: results,
					Availability: searchcore.ResultAvailability{TotalLowerBound: test.lowerBound},
				}},
				suggestions: newRecentQueries(),
			}
			recorder := httptest.NewRecorder()
			url := fmt.Sprintf(
				"http://node.test/yacysearch.html?query=amber&startRecord=%d&maximumRecords=10",
				test.offset,
			)
			endpoint.ServeHTTP(
				recorder,
				httptest.NewRequestWithContext(t.Context(), http.MethodGet, url, nil),
			)
			if recorder.Code != http.StatusOK {
				t.Fatalf("status = %d", recorder.Code)
			}
			body := recorder.Body.String()
			if got := strings.Contains(body, `rel="next"`); got != test.wantNext {
				t.Errorf("next link = %t, want %t", got, test.wantNext)
			}
			if got := strings.Contains(body, "https://example.test/"); got != test.wantRow {
				t.Errorf("result row = %t, want %t", got, test.wantRow)
			}
		})
	}
}

func TestHTMLNextPageKeepsExactTotalsAndBoundsOpenTotals(t *testing.T) {
	for _, test := range []struct {
		name       string
		lowerBound bool
		offset     int
		wantNext   bool
	}{
		{"open before horizon", true, 480, true},
		{"open at horizon", true, 490, false},
		{"exact at horizon", false, 490, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			search := &fakeSearch{response: searchcore.Response{
				TotalResults: 600, Results: make([]searchcore.Result, 10),
				Availability: searchcore.ResultAvailability{TotalLowerBound: test.lowerBound},
			}}
			recorder := httptest.NewRecorder()
			url := fmt.Sprintf(
				"http://node.test/yacysearch.html?query=amber&startRecord=%d&maximumRecords=10",
				test.offset,
			)
			(htmlEndpoint{search: search, suggestions: newRecentQueries()}).ServeHTTP(
				recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, url, nil),
			)
			if got := strings.Contains(recorder.Body.String(), `rel="next"`); got != test.wantNext {
				t.Errorf("next link = %t, want %t", got, test.wantNext)
			}
		})
	}
}

func TestHTMLNextPagePreservesExactLookahead(t *testing.T) {
	search := &fakeSearch{response: searchcore.Response{
		TotalResults: 11, Results: make([]searchcore.Result, 10),
	}}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet,
		"http://node.test/yacysearch.html?query=amber&maximumRecords=10", nil)
	(htmlEndpoint{search: search, suggestions: newRecentQueries()}).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `rel="next"`) {
		t.Fatalf("status = %d, next link absent", recorder.Code)
	}
}

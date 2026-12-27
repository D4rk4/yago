package yacysearch

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func TestHTMLLowerBoundFullPageOffersNext(t *testing.T) {
	for _, test := range []struct {
		name       string
		lowerBound bool
		count      int
		wantNext   bool
	}{
		{"open full page", true, 10, true},
		{"exact last page", false, 10, false},
		{"open short page", true, 9, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			results := make([]searchcore.Result, test.count)
			search := &fakeSearch{response: searchcore.Response{
				TotalResults: test.count, Results: results,
				Availability: searchcore.ResultAvailability{TotalLowerBound: test.lowerBound},
			}}
			recorder := httptest.NewRecorder()
			request := httptest.NewRequestWithContext(t.Context(), http.MethodGet,
				"http://node.test/yacysearch.html?query=amber&maximumRecords=10", nil)
			htmlEndpoint{
				search:      search,
				suggestions: newRecentQueries(),
			}.ServeHTTP(
				recorder,
				request,
			)
			if got := strings.Contains(recorder.Body.String(), `rel="next"`); got != test.wantNext {
				t.Fatalf("next link = %t, want %t", got, test.wantNext)
			}
		})
	}
}

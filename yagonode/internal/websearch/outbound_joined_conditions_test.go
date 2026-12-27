package websearch

import (
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func TestWebProviderPreservesNegativeJoinedTokens(t *testing.T) {
	for _, test := range []struct {
		query string
		want  string
	}{
		{"amber -real-time", "amber -real-time"},
		{"amber -node.js", "amber -node.js"},
		{"amber -1.2.3", "amber -1.2.3"},
		{`amber -"real-time"`, `amber -"real time"`},
		{"real-time node.js 1.2.3 -obsolete", "real time node.js 1.2.3 -obsolete"},
	} {
		t.Run(test.query, func(t *testing.T) {
			provider := &stubProvider{}
			request := searchcore.RequestWithParsedQuery(searchcore.Request{Query: test.query, Limit: 10})
			_, err := NewParallelSearcher(&stubSearcher{}, provider, enabled).Search(t.Context(), request)
			if err != nil || provider.calls != 1 || provider.gotQuery != test.want {
				t.Fatalf("outbound query = %q, calls = %d, error = %v, want %q", provider.gotQuery, provider.calls, err, test.want)
			}
		})
	}
}

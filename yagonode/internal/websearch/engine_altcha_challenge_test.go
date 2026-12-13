package websearch

import (
	"errors"
	"net/http"
	"testing"
)

func TestEngineOutcomeRecognizesAltchaLoader(t *testing.T) {
	for _, test := range []struct {
		name    string
		page    string
		outcome string
	}{
		{"loader", `<div><p>JavaScript is required.</p></div><script type="module" src="/js/altcha.js"></script>`, "challenge"},
		{"versioned loader", `<script src="/static/altcha.js?v=2"></script>`, "challenge"},
		{"link to loader", `<a href="/js/altcha.js">ALTCHA</a>`, "no_results"},
		{"other script", `<script src="/js/main.js?v=altcha.js"></script>`, "no_results"},
		{"similar file", `<script src="/js/altcha.json"></script>`, "no_results"},
	} {
		t.Run(test.name, func(t *testing.T) {
			provider := circuitTestProvider(func(*http.Request) (*http.Response, error) {
				return htmlResponse(http.StatusOK, test.page+"PRIVATE_PAGE"), nil
			})
			err := checkEngineLog(t, provider, http.StatusOK, test.outcome, "unavailable")
			if !errors.Is(err, errWebSearchEnginesUnavailable) {
				t.Fatalf("refusal: %v", err)
			}
		})
	}
}

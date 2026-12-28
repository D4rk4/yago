package searchvisible

import (
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func TestVisibleEvidenceDoesNotReplaceMissingStoredText(t *testing.T) {
	results := []searchcore.Result{
		{
			URL:        "https://local.example/",
			DocumentID: "local",
			Source:     searchcore.SourceLocal,
			Title:      "alpha beta",
		},
		{URL: "https://peer.example/", Source: searchcore.SourceRemote, Title: "alpha beta"},
		{URL: "https://web.example/", Source: searchcore.SourceWeb, Title: "alpha beta"},
		{URL: "https://legacy.example/", Source: searchcore.SourceGlobal, Title: "alpha beta"},
	}
	response, err := NewVisibleEvidenceSearcher(visibleResultSource{
		response: searchcore.Response{Results: results},
	}).Search(t.Context(), searchcore.Request{Terms: []string{"alpha", "beta"}})
	if err != nil {
		t.Fatal(err)
	}
	if response.Results[0].EvidenceReady || response.Results[0].FieldTermPositions != nil {
		t.Errorf("local projection became full evidence: %#v", response.Results[0])
	}
	for _, result := range response.Results[1:] {
		if !result.EvidenceReady || len(result.FieldTermPositions["title"]["alpha"]) == 0 {
			t.Errorf("visible result was not analyzed: %#v", result)
		}
	}
}

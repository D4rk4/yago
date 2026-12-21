package yagonode

import (
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/snippetfetch"
)

func TestRemoteTitleQuorumAdmitsPartialLongQueryTitle(t *testing.T) {
	search := snippetfetch.WithSnippetEnrichment(staticSearcher{resp: searchcore.Response{
		TotalResults: 2,
		Results: []searchcore.Result{
			{
				Title:   "Rooftop solar panel guide",
				URL:     "https://peer.example/quorum",
				Snippet: "Rooftop solar panel guide",
				Source:  searchcore.SourceRemote,
			},
			{
				Title:   "Solar panel guide",
				URL:     "https://peer.example/below",
				Snippet: "Solar panel guide",
				Source:  searchcore.SourceRemote,
			},
		},
	}}, nil, remoteTextEvidence)
	resp, err := search.Search(t.Context(), searchcore.Request{
		Terms: []string{
			"solar", "panel", "efficiency", "winter", "northern", "climate", "rooftop",
		},
		Verify: searchcore.VerifyFalse,
	})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(resp.Results) != 1 || resp.Results[0].URL != "https://peer.example/quorum" ||
		resp.TotalResults != 1 {
		t.Fatalf("results = %#v, total = %d", resp.Results, resp.TotalResults)
	}
}

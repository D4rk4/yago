package searchlocal

import (
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/hostrank"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
)

func resultTitles(results []searchcore.Result) []string {
	titles := make([]string, len(results))
	for i, result := range results {
		titles[i] = result.Title
	}

	return titles
}

func TestSearcherAppliesHostRankBoost(t *testing.T) {
	// "Low" outranks "High" on raw relevance; a strong host-authority score for
	// High's host must lift it to the top after rescoring.
	lowURL := "https://low.example/a"
	highURL := "https://high.example/b"
	index := &fakeIndex{response: searchindex.SearchResultSet{
		Total: 2,
		Results: []searchindex.SearchResult{
			{Title: "Low", URL: lowURL, Score: 1.0},
			{Title: "High", URL: highURL, Score: 0.9},
		},
	}}
	table, err := hostrank.NewAuthorityTable([]hostrank.AuthorityEntry{
		{
			Domain: hostrank.RegistrableDomain(
				highURL,
			),
			Evidence: hostrank.AuthorityEvidence{Score: 1, Confidence: 1},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	searcher := NewSearcherWithRanking(
		index,
		func() searchindex.RankingWeights {
			return searchindex.RankingWeights{Title: 1, HostRank: 1}
		},
		func() hostrank.AuthorityTable { return table },
	)

	resp, err := searcher.Search(t.Context(), searchcore.Request{Query: "q"})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if got := resultTitles(resp.Results); len(got) != 2 || got[0] != "High" || got[1] != "Low" {
		t.Fatalf("host-rank order = %v, want [High Low]", got)
	}
	for signal, want := range map[searchcore.RankingSignal]float64{
		searchcore.SignalAuthority: 1, searchcore.SignalAuthorityConfidence: 1,
	} {
		if got, known := resp.Results[0].Evidence.Value(signal); !known || got != want {
			t.Fatalf("authority evidence %s = %v/%v", signal.Name(), got, known)
		}
	}
}

func TestAuthorityPriorDistinguishesMissingAndKnownZero(t *testing.T) {
	table, err := hostrank.NewAuthorityTable([]hostrank.AuthorityEntry{{Domain: "known.example"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, testCase := range []struct {
		name  string
		table hostrank.AuthorityTable
		url   string
		known bool
	}{
		{"no table", nil, "https://known.example/", false},
		{"unknown domain", table, "https://unknown.example/", false},
		{"known zero", table, "https://known.example/", true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			scorer := hostRankScorer{hostWeight: 1, authorityEvidence: true, table: testCase.table}
			result := searchcore.Result{URL: testCase.url}
			if prior := scorer.authorityPrior(&result); prior != 0 {
				t.Fatalf("authority prior = %v", prior)
			}
			for _, signal := range []searchcore.RankingSignal{
				searchcore.SignalAuthority, searchcore.SignalAuthorityConfidence,
			} {
				value, known := result.Evidence.Value(signal)
				if known != testCase.known || value != 0 {
					t.Fatalf("authority evidence %s = %v/%v", signal.Name(), value, known)
				}
			}
		})
	}
}

func TestSearcherSkipsHostRankWhenWeightZero(t *testing.T) {
	index := &fakeIndex{response: searchindex.SearchResultSet{
		Total: 2,
		Results: []searchindex.SearchResult{
			{Title: "First", URL: "https://a.example/1", Score: 1.0},
			{Title: "Second", URL: "https://b.example/2", Score: 0.9},
		},
	}}
	consulted := false
	searcher := NewSearcherWithRanking(
		index,
		func() searchindex.RankingWeights { return searchindex.RankingWeights{Title: 1} },
		func() hostrank.AuthorityTable {
			consulted = true
			return hostrank.EmptyAuthorityTable()
		},
	)

	resp, err := searcher.Search(t.Context(), searchcore.Request{Query: "q"})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if consulted {
		t.Fatal("host-rank table consulted despite zero HostRank weight")
	}
	if got := resultTitles(resp.Results); got[0] != "First" {
		t.Fatalf("order changed with host-rank disabled: %v", got)
	}
}

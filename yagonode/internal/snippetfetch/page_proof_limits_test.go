package snippetfetch

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func unprovenPeerRows(total int) []searchcore.Result {
	rows := make([]searchcore.Result, 0, total)
	for i := range total {
		rows = append(rows, peerRow(fmt.Sprintf("https://peer.example/p%d", i), "peer row"))
	}

	return rows
}

func matchingPageAfter(delay time.Duration) TextFetcher {
	return func(ctx context.Context, _ string) (string, error) {
		select {
		case <-time.After(delay):
			return "zephyr", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

func TestPagesAreFetchedOnlyForTheRowsMissingToTen(t *testing.T) {
	for kept, fetches := range map[int]int{0: 10, 7: 3, 9: 1, 10: 0, 11: 0} {
		t.Run(fmt.Sprintf("%d kept rows", kept), func(t *testing.T) {
			rows := unprovenPeerRows(12)
			for i := range kept {
				rows = append(rows, searchcore.Result{
					URL:    fmt.Sprintf("https://local.example/p%d", i),
					Source: searchcore.SourceLocal,
				})
			}
			fetcher := &scriptedFetcher{pages: map[string]string{}}
			search := WithSnippetEnrichment(
				innerSearcher{resp: searchcore.Response{TotalResults: len(rows), Results: rows}},
				NewEnricher(fetcher.fetch),
				testTextEvidence,
			)
			response, err := search.Search(t.Context(), searchcore.Request{
				Terms: []string{"zephyr"},
			})
			if err != nil || len(response.Results) != kept || response.TotalResults != kept {
				t.Fatalf("response = %#v, err = %v", response, err)
			}
			if fetcher.calls != fetches {
				t.Fatalf("fetches = %d, want %d", fetcher.calls, fetches)
			}
		})
	}
}

func TestTenPagesShareOnePageStage(t *testing.T) {
	for name, test := range map[string]struct {
		answer time.Duration
		kept   int
	}{
		"pages in time": {answer: EnrichmentBudget - time.Millisecond, kept: 10},
		"late pages":    {answer: EnrichmentBudget + time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				search := WithSnippetEnrichment(
					innerSearcher{resp: searchcore.Response{Results: unprovenPeerRows(10)}},
					NewEnricher(matchingPageAfter(test.answer)),
					testTextEvidence,
				)
				started := time.Now()
				response, err := search.Search(t.Context(), searchcore.Request{
					Terms: []string{"zephyr"},
				})
				if err != nil || len(response.Results) != test.kept {
					t.Fatalf("results = %d, err = %v", len(response.Results), err)
				}
				if elapsed := time.Since(started); elapsed > EnrichmentBudget {
					t.Fatalf("page stage took %s", elapsed)
				}
			})
		})
	}
}

func TestCallerDeadlineInThePageStageKeepsTheProvenRows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		proven := peerRow("https://peer.example/proven", "zephyr")
		search := WithSnippetEnrichment(
			innerSearcher{resp: searchcore.Response{
				Results: append(unprovenPeerRows(3), proven),
			}},
			NewEnricher(matchingPageAfter(EnrichmentBudget-time.Millisecond)),
			testTextEvidence,
		)
		ctx, cancel := context.WithTimeout(t.Context(), EnrichmentBudget/2)
		defer cancel()
		started := time.Now()
		response, err := search.Search(ctx, searchcore.Request{Terms: []string{"zephyr"}})
		if err != nil || len(response.Results) != 1 || response.Results[0].URL != proven.URL {
			t.Fatalf("response = %+v, err = %v", response, err)
		}
		if elapsed := time.Since(started); elapsed != EnrichmentBudget/2 {
			t.Fatalf("page stage took %s", elapsed)
		}
	})
}

package rankingtrain

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/learnedrank"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searcheval"
	"github.com/D4rk4/yago/yagonode/internal/searchsession"
)

type boundedRankingSource struct {
	results  []searchcore.Result
	requests []searchcore.Request
}

func (source *boundedRankingSource) Search(
	_ context.Context,
	request searchcore.Request,
) (searchcore.Response, error) {
	source.requests = append(source.requests, request)
	limit := min(request.Limit, len(source.results))

	return searchcore.Response{
		Request: request, TotalResults: len(source.results),
		Results: append([]searchcore.Result(nil), source.results[:limit]...),
	}, nil
}

func TestEvaluationMatchesFirstServingWindow(t *testing.T) {
	results := make([]searchcore.Result, 150)
	for index := range results {
		host := "crowded.example"
		if index >= learnedrank.DefaultCandidateWindow {
			host = fmt.Sprintf("tail-%03d.example", index)
		}
		results[index] = rankingFixtureResult(
			fmt.Sprintf("https://%s/%03d", host, index),
			float64(len(results)-index), float64(index),
		)
		results[index].Host = host
	}
	query := "synthetic"
	source := &boundedRankingSource{results: results}
	evidence := searchcore.NewLexicalEvidenceSearcher(source)
	datasets, err := retrieveCandidateDatasets(t.Context(), evidence, []searcheval.Judgment{{
		Query: query, Relevant: map[string]int{results[0].URL: 3},
	}})
	if err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { return time.Unix(0, 0) }
	offline := baselineObservation(datasets[0], clock)
	live := searchsession.NewStableWindow(searchcore.NewFinalRankingSearcher(evidence))
	response, err := live.Search(t.Context(), searchcore.RequestWithParsedQuery(searchcore.Request{
		Query: query, Limit: 10,
	}))
	if err != nil {
		t.Fatal(err)
	}
	serving := canonicalRankedCandidates(response.Results)
	if len(offline.Candidates) < len(serving) {
		t.Fatalf(
			"evaluation returned %d results, serving returned %d",
			len(offline.Candidates),
			len(serving),
		)
	}
	if !reflect.DeepEqual(offline.Candidates[:len(serving)], serving) {
		t.Fatalf(
			"evaluation first page = %v, serving = %v",
			parityURLs(offline.Candidates[:len(serving)]),
			parityURLs(serving),
		)
	}
	if len(source.requests) != 2 ||
		source.requests[0].Limit != learnedrank.DefaultCandidateWindow ||
		source.requests[0].Limit != source.requests[1].Limit {
		t.Fatalf("candidate requests = %+v", source.requests)
	}
	if len(offline.Candidates) != 51 {
		t.Fatalf("evaluation window has %d results", len(offline.Candidates))
	}
}

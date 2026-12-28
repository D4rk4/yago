package yagonode

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/learnedrank"
	"github.com/D4rk4/yago/yagonode/internal/rankfit"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searcheval"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
	"github.com/D4rk4/yago/yagonode/internal/searchsession"
)

type rankingParityIndex struct {
	searchindex.SearchIndex
	pools    [][]string
	evidence [][]searchindex.SearchResult
}

func (index *rankingParityIndex) Search(
	ctx context.Context, request searchindex.SearchRequest,
) (searchindex.SearchResultSet, error) {
	response, err := index.SearchIndex.Search(ctx, request)
	if err != nil {
		return response, fmt.Errorf("retrieve parity candidates: %w", err)
	}
	urls := make([]string, len(response.Results))
	for position, result := range response.Results {
		urls[position] = result.URL
	}
	index.pools = append(index.pools, urls)

	return response, nil
}

func (index *rankingParityIndex) SearchEvidence(
	ctx context.Context, request searchindex.SearchRequest, results []searchindex.SearchResult,
) ([]searchindex.SearchResult, error) {
	source := index.SearchIndex.(searchindex.SearchEvidenceSource)
	response, err := source.SearchEvidence(ctx, request, results)
	if err != nil {
		return response, fmt.Errorf("retrieve parity evidence: %w", err)
	}
	index.evidence = append(index.evidence, response)

	return response, nil
}

func TestTrainingVisibleEvidenceMatchesServingAndExplanation(t *testing.T) {
	index := rankingParityBleveIndex(t)
	for _, family := range []string{"none", "linear", "histogram"} {
		t.Run(family, func(t *testing.T) {
			rankingVisibleEvidenceParity(t, index, rankingParityRanker(t, family))
		})
	}
}

func rankingVisibleEvidenceParity(
	t *testing.T,
	index *searchindex.BleveMemoryIndex,
	ranker *learnedrank.Ranker,
) {
	t.Helper()
	trainingIndex := &rankingParityIndex{SearchIndex: index}
	servingIndex := &rankingParityIndex{SearchIndex: index}
	training := newRankingTrainingCandidateSource(trainingIndex, nil, nil, nil)
	request := searchcore.RequestWithParsedQuery(searchcore.Request{
		Query: "alpha beta", Source: searchcore.SourceLocal, Limit: 100,
		RankingFeatures: true,
	})
	candidates, err := training.Search(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates.Results) != 40 {
		t.Fatalf("training candidate count = %d, want 40", len(candidates.Results))
	}
	firstWindow := request
	firstWindow.Limit = searchsession.FirstWindowRetrievalDepth()
	if ranker != nil {
		outcome, rankErr := ranker.Rerank(firstWindow, candidates.Results)
		if rankErr != nil {
			t.Fatal(rankErr)
		}
		candidates.Results = outcome.Results
	}
	offline := searchcore.FinalizeRanking(candidates, firstWindow).Results[:10]

	assembly := publicSearchAssembly{learnedRanker: ranker}
	local := newLocalRankingSearcher(servingIndex, nil, nil)
	retrieval := assemblePublicRetrievalSearcher(local, nil, assembly)
	serving := searchsession.NewStableWindow(assembleRankingStages(retrieval, assembly))
	pageRequest := request
	pageRequest.Limit = 10
	page, err := serving.Search(t.Context(), pageRequest)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(trainingIndex.pools, servingIndex.pools) {
		t.Fatalf(
			"raw retrieval pools differ: training=%v serving=%v",
			trainingIndex.pools,
			servingIndex.pools,
		)
	}
	if !reflect.DeepEqual(trainingIndex.evidence, servingIndex.evidence) ||
		len(trainingIndex.evidence) == 0 {
		t.Fatal("training and serving evidence differs")
	}
	measured, unknown := 0, 0
	for _, result := range trainingIndex.evidence[0] {
		if result.EvidenceReady {
			measured++
		} else {
			unknown++
		}
	}
	if measured != 30 || unknown != 10 {
		t.Fatalf("measured evidence = %d, unknown evidence = %d", measured, unknown)
	}
	offlineURLs, servingURLs := rankingParityURLs(offline), rankingParityURLs(page.Results)
	offlineNDCG, servingNDCG := rankingParityNDCG(
		t,
		offline,
	), rankingParityNDCG(
		t,
		page.Results,
	)
	t.Logf(
		"raw pool=%d, offline NDCG@10=%.8f, serving NDCG@10=%.8f",
		len(candidates.Results),
		offlineNDCG,
		servingNDCG,
	)
	if !reflect.DeepEqual(offlineURLs, servingURLs) || offlineNDCG != servingNDCG {
		t.Errorf("training order = %v, serving order = %v", offlineURLs, servingURLs)
	}
	checkRankingExplanationParity(t, index, ranker, request.Query, servingURLs)
}

func checkRankingExplanationParity(
	t *testing.T, index *searchindex.BleveMemoryIndex, ranker *learnedrank.Ranker,
	query string, servingURLs []string,
) {
	t.Helper()
	endpoint := newSearchExplainEndpoint(index, nil, nil, ranker, nil)
	explained, err := endpoint.localRankingOutcome(
		t.Context(),
		query,
		searchindex.DefaultRankingWeights(),
	)
	if err != nil {
		t.Fatal(err)
	}
	explanationURLs := rankingParityURLs(explained.ranking.Results)
	if !reflect.DeepEqual(explanationURLs, servingURLs) {
		t.Errorf("local explanation order = %v, serving order = %v", explanationURLs, servingURLs)
	}
}

func rankingParityBleveIndex(t *testing.T) *searchindex.BleveMemoryIndex {
	t.Helper()
	index, err := searchindex.NewBleveMemoryIndex(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	for position := range 40 {
		title, text := "alpha beta", "alpha beta"
		if position%2 == 0 || position < 10 {
			title, text = "beta", "alpha"
		}
		if position >= 10 && position%4 == 1 {
			title, text = "alpha filler filler beta", "alpha filler filler beta"
		}
		document := documentstore.Document{
			NormalizedURL: fmt.Sprintf("https://item-%03d.example/", position),
			Title:         title, ExtractedText: text, Language: "en",
		}
		if err := index.Index(t.Context(), document); err != nil {
			t.Fatal(err)
		}
	}

	return index
}

func rankingParityRanker(t *testing.T, family string) *learnedrank.Ranker {
	t.Helper()
	if family == "none" {
		return nil
	}
	var snapshot learnedrank.Snapshot
	if family == "linear" {
		snapshot = rankingParityLinearSnapshot(t)
	} else {
		snapshot = rankingParityHistogramSnapshot(t)
	}
	ranker, err := learnedrank.NewRanker(100)
	if err != nil {
		t.Fatal(err)
	}
	if err := ranker.Activate(snapshot); err != nil {
		t.Fatal(err)
	}

	return ranker
}

func rankingParityLinearSnapshot(t *testing.T) learnedrank.Snapshot {
	t.Helper()
	definitions := learnedrank.FeatureDefinitions()
	weights := make([]float64, len(definitions))
	for index, definition := range definitions {
		if definition.Name == searchcore.SignalGlobalProximity.Name() {
			weights[index] = 1
		}
	}
	model, err := rankfit.NewLinearLambdaRankModel(definitions, weights)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := learnedrank.NewLinearSnapshot("visible-parity", model)
	if err != nil {
		t.Fatal(err)
	}

	return snapshot
}

func rankingParityHistogramSnapshot(t *testing.T) learnedrank.Snapshot {
	t.Helper()
	low, _, lowErr := learnedrank.MapRankingEvidence(searchcore.NewRankingEvidence(
		searchcore.RankingSignalValue{Signal: searchcore.SignalGlobalProximity, Value: 0.1},
	))
	high, _, highErr := learnedrank.MapRankingEvidence(searchcore.NewRankingEvidence(
		searchcore.RankingSignalValue{Signal: searchcore.SignalGlobalProximity, Value: 0.9},
	))
	if lowErr != nil || highErr != nil {
		t.Fatalf("map feature evidence: %v, %v", lowErr, highErr)
	}
	first, firstErr := rankfit.NewRankingExample("low", 0, low)
	second, secondErr := rankfit.NewRankingExample("high", 3, high)
	if firstErr != nil || secondErr != nil {
		t.Fatalf("build ranking examples: %v, %v", firstErr, secondErr)
	}
	group, err := rankfit.NewQueryGroup("training", []rankfit.RankingExample{first, second})
	if err != nil {
		t.Fatal(err)
	}
	options := rankfit.DefaultHistogramLambdaMARTTrainingOptions()
	options.MinimumLeafExamples = 1
	model, report, err := rankfit.TrainHistogramLambdaMART(
		t.Context(), learnedrank.FeatureDefinitions(), []rankfit.QueryGroup{group}, options,
	)
	if err != nil || report.Trees == 0 {
		t.Fatalf("train histogram: trees=%d, error=%v", report.Trees, err)
	}
	snapshot, err := learnedrank.NewHistogramSnapshot("visible-parity", model)
	if err != nil {
		t.Fatal(err)
	}

	return snapshot
}

func rankingParityURLs(results []searchcore.Result) []string {
	urls := make([]string, len(results))
	for index, result := range results {
		urls[index] = result.URL
	}

	return urls
}

func rankingParityNDCG(t *testing.T, results []searchcore.Result) float64 {
	t.Helper()
	candidates := make([]searcheval.RankedCandidate, len(results))
	for index, result := range results {
		candidates[index] = searcheval.RankedCandidate{URL: result.URL}
	}
	metrics, err := searcheval.MeasureObservation(searcheval.QueryObservation{
		ID: "visible-evidence", Judgment: searcheval.CanonicalJudgment{
			Query: "alpha beta", RelevantClusters: map[string]int{
				"https://item-021.example/": 3, "https://item-013.example/": 0,
			},
		}, Candidates: candidates,
	})
	if err != nil {
		t.Fatal(err)
	}

	return metrics.NDCGAt10
}

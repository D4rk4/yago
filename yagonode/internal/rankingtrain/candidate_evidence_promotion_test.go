package rankingtrain

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/learnedrank"
	"github.com/D4rk4/yago/yagonode/internal/rankfit"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func TestPromotionComparesLegacyAndCandidateWithUnknownTextEvidence(t *testing.T) {
	definitions := learnedrank.FeatureDefinitions()
	weights := make([]float64, len(definitions))
	for index, definition := range definitions {
		if definition.Name == searchcore.SignalTermCoverage.Name() {
			weights[index] = 1
		}
	}
	linear, err := rankfit.NewLinearLambdaRankModel(definitions, weights)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := learnedrank.NewLinearSnapshot("candidate", linear)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := learnedrank.ParseSnapshot([]byte(strings.Replace(
		string(encoded), "yago-linear-lambdarank-v2", "yago-linear-lambdarank-v1", 1,
	)))
	if err != nil {
		t.Fatal(err)
	}
	incumbent, err := trainedRankingModelForSnapshot(legacy)
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := trainedRankingModelForSnapshot(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	query := "amber lantern"
	results := []searchcore.Result{
		{URL: "https://unknown.example/", Score: 3, Evidence: searchcore.NewRankingEvidence(
			searchcore.RankingSignalValue{Signal: searchcore.SignalRetrievalScore, Value: 3},
		)},
		{URL: "https://low.example/", Score: 2, Evidence: searchcore.NewRankingEvidence(
			searchcore.RankingSignalValue{Signal: searchcore.SignalRetrievalScore, Value: 2},
			searchcore.RankingSignalValue{Signal: searchcore.SignalTermCoverage, Value: 0.4},
		)},
		{URL: "https://high.example/", Score: 1, Evidence: searchcore.NewRankingEvidence(
			searchcore.RankingSignalValue{Signal: searchcore.SignalRetrievalScore, Value: 1},
			searchcore.RankingSignalValue{Signal: searchcore.SignalTermCoverage, Value: 0.8},
		)},
	}
	dataset, err := buildQueryDataset(gradedJudgment{
		query: query, relevant: map[string]int{"https://unknown.example/": 3},
	}, results)
	if err != nil {
		t.Fatal(err)
	}
	dataset.request.SiteHost = "example"
	source := &scriptedSearcher{results: map[string][]searchcore.Result{query: results}}
	comparison, err := evaluateRankingModel(
		t.Context(), source, candidate, []queryDataset{dataset},
		rankingEvaluationConfig{incumbent: &incumbent},
	)
	if err != nil {
		t.Fatal(err)
	}
	if comparison.Incumbent == nil || comparison.Candidate.Metrics.NDCGAt10 !=
		comparison.Incumbent.Metrics.NDCGAt10 || comparison.Candidate.Metrics.NDCGAt10 >=
		comparison.Baseline.Metrics.NDCGAt10 {
		t.Fatalf("evidence comparison = %#v", comparison)
	}
}

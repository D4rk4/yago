package rankingtrain

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/learnedrank"
	"github.com/D4rk4/yago/yagonode/internal/rankfit"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searcheval"
)

func TestFrozenRankingMatchesServing(t *testing.T) {
	judgments, source := rankingFixture()
	training, err := retrieveCandidateDatasets(t.Context(), source, judgments)
	if err != nil {
		t.Fatal(err)
	}
	families := []ModelFamily{"", FamilyLinearLambdaRank, FamilyHistogramLambdaMART}
	for _, family := range families {
		t.Run(string(family), func(t *testing.T) {
			model, ranker := parityModels(t, family, training)
			for _, scenario := range parityScenarios() {
				t.Run(scenario.name, func(t *testing.T) {
					assertParityScenario(t, family, model, ranker, scenario)
				})
			}
		})
	}
}

func TestLegacySnapshotEvaluationMatchesServing(t *testing.T) {
	judgments, source := rankingFixture()
	training, err := retrieveCandidateDatasets(t.Context(), source, judgments)
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range []ModelFamily{FamilyLinearLambdaRank, FamilyHistogramLambdaMART} {
		t.Run(string(family), func(t *testing.T) {
			model, ranker := legacyParityModel(t, family, training)
			assertParityScenario(t, family, model, ranker, parityScenarios()[1])
		})
	}
}

func legacyParityModel(
	t *testing.T,
	family ModelFamily,
	training []queryDataset,
) (trainedRankingModel, *learnedrank.Ranker) {
	t.Helper()
	_, snapshot, _, err := trainRankingModel(t.Context(), family, "legacy", training)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	legacy := strings.Replace(string(encoded), "-v2", "-v1", 1)
	snapshot, err = learnedrank.ParseSnapshot([]byte(legacy))
	if err != nil {
		t.Fatal(err)
	}
	model, err := trainedRankingModelForSnapshot(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	ranker, err := learnedrank.NewRanker(ModelCandidateWindow)
	if err != nil {
		t.Fatal(err)
	}
	if err := ranker.Activate(snapshot); err != nil {
		t.Fatal(err)
	}

	return model, ranker
}

func parityModels(
	t *testing.T,
	family ModelFamily,
	training []queryDataset,
) (trainedRankingModel, *learnedrank.Ranker) {
	t.Helper()
	ranker, err := learnedrank.NewRanker(learnedrank.DefaultCandidateWindow)
	if err != nil {
		t.Fatal(err)
	}
	if family == "" {
		return trainedRankingModel{}, ranker
	}
	model, snapshot, _, err := trainRankingModel(t.Context(), family, "parity", training)
	if err != nil {
		t.Fatal(err)
	}
	if err := ranker.Activate(snapshot); err != nil {
		t.Fatal(err)
	}

	return model, ranker
}

func assertParityScenario(
	t *testing.T,
	family ModelFamily,
	model trainedRankingModel,
	ranker *learnedrank.Ranker,
	scenario parityScenario,
) {
	t.Helper()
	request := searchcore.RequestWithParsedQuery(searchcore.Request{
		Query: "synthetic query", Limit: MaximumCandidatesPerQuery,
		IncludeDomains: scenario.includeDomains,
	})
	judgment := gradedJudgment{query: request.Query, relevant: scenario.grades}
	dataset, err := buildQueryDataset(judgment, scenario.results)
	if err != nil {
		t.Fatal(err)
	}
	dataset.request = request
	offline := parityOfflineObservation(t, family, model, dataset)
	liveSource := &scriptedSearcher{results: map[string][]searchcore.Result{
		request.Query: scenario.results,
	}}
	live := searchcore.NewFinalRankingSearcher(learnedrank.NewSearcher(liveSource, ranker))
	response, err := live.Search(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	explainedRequest := request
	explainedRequest.Explain = true
	explained, err := live.Search(t.Context(), explainedRequest)
	if err != nil {
		t.Fatal(err)
	}
	serving := rankedObservation(dataset, response.Results, 0)
	if !reflect.DeepEqual(serving.Candidates, canonicalRankedCandidates(explained.Results)) {
		t.Fatal("explanation changed the result order")
	}
	assertParityScenarioCoverage(t, family, scenario, response.Results)
	assertParityReports(t, offline, serving)
}

func parityOfflineObservation(
	t *testing.T,
	family ModelFamily,
	model trainedRankingModel,
	dataset queryDataset,
) searcheval.QueryObservation {
	t.Helper()
	clock := func() time.Time { return time.Unix(0, 0) }
	if family == "" {
		return baselineObservation(dataset, clock)
	}
	ranker, err := evaluationRanker(model)
	if err != nil {
		t.Fatal(err)
	}
	observation, err := learnedObservation(ranker, dataset, clock)
	if err != nil {
		t.Fatal(err)
	}

	return observation
}

func assertParityScenarioCoverage(
	t *testing.T,
	family ModelFamily,
	scenario parityScenario,
	results []searchcore.Result,
) {
	t.Helper()
	if scenario.name == "model window and tail representative" {
		assertParityTail(t, scenario, results)
	}
	if family != "" && scenario.name == "model relevance" {
		negative := false
		for _, result := range results {
			negative = negative || result.Score < 0
		}
		if !negative {
			t.Fatal("scenario did not exercise a negative model score")
		}
	}
}

func assertParityTail(t *testing.T, scenario parityScenario, results []searchcore.Result) {
	t.Helper()
	if len(results) != len(scenario.results)-1 {
		t.Fatalf("cluster was not consolidated: %d results", len(results))
	}
	representative := false
	for _, result := range results {
		representative = representative ||
			result.URL == scenario.results[len(scenario.results)-1].URL
		if result.URL == scenario.results[ModelCandidateWindow].URL &&
			result.Score != scenario.results[ModelCandidateWindow].Score {
			t.Fatal("model changed the unscored tail")
		}
	}
	if !representative {
		t.Fatal("tail representative was not selected")
	}
}

func assertParityReports(t *testing.T, offline, serving searcheval.QueryObservation) {
	t.Helper()
	offlineReport, err := searcheval.EvaluateHeldout([]searcheval.QueryObservation{offline})
	if err != nil {
		t.Fatal(err)
	}
	servingReport, err := searcheval.EvaluateHeldout([]searcheval.QueryObservation{serving})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("evaluation URLs=%v NDCG@10=%.5f; serving URLs=%v NDCG@10=%.5f",
		parityURLs(offline.Candidates), offlineReport.Metrics.NDCGAt10,
		parityURLs(serving.Candidates), servingReport.Metrics.NDCGAt10)
	if !reflect.DeepEqual(offline.Candidates, serving.Candidates) ||
		!reflect.DeepEqual(offlineReport, servingReport) {
		t.Errorf("evaluation and serving differ")
	}
}

type parityScenario struct {
	name           string
	results        []searchcore.Result
	grades         map[string]int
	includeDomains []string
}

func parityScenarios() []parityScenario {
	rows := make([]searchcore.Result, 3)
	for index, quality := range []float64{0, 0.5, 1} {
		host := fmt.Sprintf("%c.example", 'a'+index)
		rows[index] = rankingFixtureResult("https://"+host+"/", 1-0.01*float64(index), quality)
		rows[index].Host = host
		rows[index].Title = []string{"separate topic", "synthetic query guide", "synthetic query reference"}[index]
	}
	grades := map[string]int{rows[0].URL: 0, rows[1].URL: 2, rows[2].URL: 3}
	mixed := append([]searchcore.Result(nil), rows...)
	mixed[0].Source = searchcore.SourceLocal
	mixed[1].Source = searchcore.SourceWeb
	mixed[1].Evidence = searchcore.RankingEvidence{}
	mixed[2].Source = searchcore.SourceRemote
	duplicates := append([]searchcore.Result(nil), rows...)
	duplicates[0].ClusterID = "shared"
	duplicates[0].RepresentativeURL = duplicates[2].URL
	duplicates[2].ClusterID = "shared"
	duplicates[2].RepresentativeURL = duplicates[2].URL
	ties := append([]searchcore.Result(nil), rows...)
	for index := range ties {
		ties[index].Evidence = rows[1].Evidence
	}
	window := make([]searchcore.Result, ModelCandidateWindow+2)
	for index := range window {
		host := fmt.Sprintf("window-%03d.example", index)
		window[index] = rankingFixtureResult(
			"https://"+host+"/",
			200-float64(index),
			float64(index),
		)
		window[index].Host = host
	}
	window[0].ClusterID = "window-cluster"
	window[0].RepresentativeURL = window[len(window)-1].URL
	window[len(window)-1].ClusterID = "window-cluster"
	window[len(window)-1].RepresentativeURL = window[len(window)-1].URL
	crowded := append([]searchcore.Result(nil), rows...)
	for index := range crowded {
		crowded[index].Host = fmt.Sprintf("%c.shared.example.co.uk", 'a'+index)
		crowded[index].URL = "https://" + crowded[index].Host + "/"
	}
	crowded = append(crowded, rows[2])
	return []parityScenario{
		{name: "model relevance", results: rows, grades: grades},
		{name: "missing mixed sources", results: mixed, grades: grades},
		{name: "cluster representative", results: duplicates, grades: grades},
		{name: "equal model scores", results: ties, grades: grades},
		{
			name:           "domain policy",
			results:        rows,
			grades:         grades,
			includeDomains: []string{"b.example"},
		},
		{name: "registrable domain crowding", results: crowded, grades: grades},
		{
			name:    "model window and tail representative",
			results: window,
			grades:  map[string]int{window[0].URL: 3},
		},
	}
}

func parityURLs(candidates []searcheval.RankedCandidate) []string {
	urls := make([]string, len(candidates))
	for index, candidate := range candidates {
		urls[index] = candidate.URL
	}
	return urls
}

func TestIncompleteJudgmentsDoNotCreatePreferencePairs(t *testing.T) {
	results := []searchcore.Result{
		rankingFixtureResult("https://positive.example/", 3, 1),
		rankingFixtureResult("https://negative.example/", 2, 0),
		rankingFixtureResult("https://unknown.example/", 1, 0.5),
	}
	for _, test := range []struct {
		name   string
		grades map[string]int
		pairs  int
	}{
		{name: "explicit zero", grades: map[string]int{results[0].URL: 3, results[1].URL: 0}, pairs: 1},
		{name: "absent", grades: map[string]int{results[0].URL: 3}, pairs: 0},
		{name: "all judged", grades: map[string]int{results[0].URL: 3, results[1].URL: 0, results[2].URL: 1}, pairs: 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			judgments, err := canonicalGradedJudgments([]searcheval.Judgment{{
				Query: "synthetic", Relevant: test.grades,
			}})
			if err != nil {
				t.Fatal(err)
			}
			dataset, err := buildQueryDataset(judgments[0], results)
			if err != nil {
				t.Fatal(err)
			}
			pairs, err := countPreferencePairs(t.Context(), []rankfit.QueryGroup{dataset.group})
			if err != nil || pairs != test.pairs {
				t.Fatalf("preference pairs = %d, want %d, err=%v", pairs, test.pairs, err)
			}
		})
	}
}

func TestDomainMetricUsesRegistrableDomains(t *testing.T) {
	results := []searchcore.Result{
		{URL: "https://a.example.co.uk/", Host: "a.example.co.uk"},
		{URL: "https://b.example.co.uk/", Host: "b.example.co.uk"},
		{URL: "https://other.co.uk/", Host: "other.co.uk"},
	}
	observation := searcheval.QueryObservation{
		ID: "synthetic", Candidates: canonicalRankedCandidates(results),
	}
	report, err := searcheval.EvaluateHeldout([]searcheval.QueryObservation{observation})
	if err != nil || report.Metrics.UniqueRegistrableDomainCoverage != 2.0/3 {
		t.Fatalf(
			"registrable domain coverage = %v, want 2/3, err=%v",
			report.Metrics.UniqueRegistrableDomainCoverage,
			err,
		)
	}
}

package rankingtrain

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/learnedrank"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searcheval"
)

func TestEvaluateRankingModelHandlesNoopCancellationAndModelErrors(t *testing.T) {
	baseline := []searchcore.Result{{
		URL:   "https://only.example",
		Score: 1,
	}}
	ranker, err := evaluationRanker(trainedRankingModel{})
	if err != nil {
		t.Fatal(err)
	}
	unchanged, err := ranker.Rerank(searchcore.Request{}, baseline)
	if err != nil || len(unchanged.Results) != 1 || unchanged.Results[0].URL != baseline[0].URL ||
		unchanged.Results[0].Score != baseline[0].Score {
		t.Fatalf("no-op ranking = %+v, %v", unchanged, err)
	}
	baseline[0].Score = 9
	if unchanged.Results[0].Score == 9 {
		t.Fatal("ranked candidates alias the baseline")
	}

	dataset := preferenceDataset(t)
	if _, err := evaluationRanker(
		trainedRankingModel{family: ModelFamily("future")},
	); err == nil {
		t.Fatal("unsupported model family ranked candidates")
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := evaluateRankingModel(
		cancelled,
		&scriptedSearcher{},
		trainedRankingModel{},
		[]queryDataset{{}},
		rankingEvaluationConfig{},
	); !errors.Is(
		err,
		context.Canceled,
	) {
		t.Fatalf("evaluation cancellation error = %v", err)
	}
	if _, err := evaluateRankingModel(
		t.Context(),
		&scriptedSearcher{},
		trainedRankingModel{family: ModelFamily("future")},
		[]queryDataset{dataset},
		rankingEvaluationConfig{},
	); err == nil || !strings.Contains(err.Error(), "rank query") {
		t.Fatalf("ranking error = %v", err)
	}
}

func TestEvaluateRankingModelPropagatesCanonicalEvaluationErrors(t *testing.T) {
	if _, err := evaluateRankingModel(
		t.Context(),
		&scriptedSearcher{},
		trainedRankingModel{},
		[]queryDataset{{}},
		rankingEvaluationConfig{},
	); err == nil || !strings.Contains(err.Error(), "baseline") {
		t.Fatalf("baseline evaluation error = %v", err)
	}

	dataset := preferenceDataset(t)
	model, _, _, err := trainRankingModel(
		t.Context(),
		FamilyLinearLambdaRank,
		"revision",
		[]queryDataset{dataset},
	)
	if err != nil {
		t.Fatalf("trainRankingModel: %v", err)
	}
	dataset.results[0].URL = ""
	dataset.results[0].ClusterID = ""
	if _, err := evaluateRankingModel(
		t.Context(),
		&scriptedSearcher{},
		model,
		[]queryDataset{dataset},
		rankingEvaluationConfig{},
	); err == nil || !strings.Contains(err.Error(), "candidate") {
		t.Fatalf("candidate evaluation error = %v", err)
	}
	incumbent := trainedRankingModel{}
	if _, err := evaluateRankingModel(
		t.Context(),
		&scriptedSearcher{},
		trainedRankingModel{},
		[]queryDataset{{}},
		rankingEvaluationConfig{incumbent: &incumbent},
	); err == nil || !strings.Contains(err.Error(), "active incumbent") {
		t.Fatalf("incumbent evaluation error = %v", err)
	}
	invalidIncumbent := trainedRankingModel{family: ModelFamily("future")}
	dataset = preferenceDataset(t)
	if _, err := evaluateRankingModel(
		t.Context(),
		&scriptedSearcher{},
		model,
		[]queryDataset{dataset},
		rankingEvaluationConfig{incumbent: &invalidIncumbent},
	); err == nil || !strings.Contains(err.Error(), "with active incumbent") {
		t.Fatalf("incumbent ranking error = %v", err)
	}
}

func TestEvaluationRankerRejectsInvalidWindowAndActivationFailure(t *testing.T) {
	activate := (*learnedrank.Ranker).Activate
	if _, err := newEvaluationRanker(trainedRankingModel{}, 1, activate); err == nil {
		t.Fatal("invalid candidate window was accepted")
	}
	dataset := preferenceDataset(t)
	model, _, _, err := trainRankingModel(
		t.Context(), FamilyLinearLambdaRank, "evaluation", []queryDataset{dataset},
	)
	if err != nil {
		t.Fatal(err)
	}
	sentinel := errors.New("activation failed")
	if _, err := newEvaluationRanker(model, ModelCandidateWindow,
		func(*learnedrank.Ranker, learnedrank.Snapshot) error { return sentinel },
	); !errors.Is(err, sentinel) {
		t.Fatalf("activation error = %v", err)
	}
	if _, err := newEvaluationRanker(model, ModelCandidateWindow, activate); err != nil {
		t.Fatalf("valid model refused: %v", err)
	}
}

func TestEvaluationRejectsInvalidEvidenceInEachRankingArm(t *testing.T) {
	dataset := preferenceDataset(t)
	model, _, _, err := trainRankingModel(
		t.Context(), FamilyLinearLambdaRank, "evaluation", []queryDataset{dataset},
	)
	if err != nil {
		t.Fatal(err)
	}
	bad := rankingFixtureResult("https://invalid.example/", 1, 1e13)
	invalidServing := dataset
	invalidServing.results = []searchcore.Result{bad}
	for _, test := range []struct {
		name      string
		candidate trainedRankingModel
		incumbent *trainedRankingModel
		want      string
	}{
		{name: "candidate", candidate: model, want: "rank query"},
		{name: "incumbent", incumbent: &model, want: "active incumbent"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := evaluateRankingModel(
				t.Context(), &depthRankingSource{}, test.candidate, []queryDataset{invalidServing},
				rankingEvaluationConfig{incumbent: test.incumbent},
			)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("serving ranking error = %v", err)
			}
		})
	}
	ranker, err := evaluationRanker(model)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name      string
		candidate *learnedrank.Ranker
		incumbent *learnedrank.Ranker
		want      string
	}{
		{name: "candidate", candidate: ranker, want: "rank deep query"},
		{name: "incumbent", candidate: ranker, incumbent: ranker, want: "active incumbent"},
	} {
		t.Run("deep "+test.name, func(t *testing.T) {
			_, _, _, err := evaluateDeepRanking(
				t.Context(), &depthRankingSource{deep: []searchcore.Result{bad}},
				dataset, test.candidate, test.incumbent,
			)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("deep ranking error = %v", err)
			}
		})
	}
}

func TestEvaluationReportsRejectInvalidObservationsAndDuplicateQueries(t *testing.T) {
	valid := searcheval.QueryObservation{ID: "valid"}
	invalid := searcheval.QueryObservation{
		ID:         "invalid",
		Candidates: []searcheval.RankedCandidate{{}},
	}
	for _, test := range []struct {
		name                           string
		baseline, incumbent, candidate searcheval.QueryObservation
		hasIncumbent                   bool
	}{
		{name: "baseline", baseline: invalid, candidate: valid},
		{name: "candidate", baseline: valid, candidate: invalid},
		{name: "incumbent", baseline: valid, incumbent: invalid, candidate: valid, hasIncumbent: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, _, _, err := measureRankingObservations(
				test.baseline, test.incumbent, test.candidate, test.hasIncumbent,
			)
			if err == nil || !strings.Contains(err.Error(), test.name) {
				t.Fatalf("observation error = %v", err)
			}
		})
	}
	one := []searcheval.QueryMetrics{{ID: "one"}}
	duplicate := []searcheval.QueryMetrics{{ID: "one"}, {ID: "one"}}
	for _, test := range []struct {
		name                           string
		baseline, incumbent, candidate []searcheval.QueryMetrics
		hasIncumbent                   bool
	}{
		{name: "baseline", baseline: duplicate, candidate: one},
		{name: "candidate", baseline: one, candidate: duplicate},
		{name: "incumbent", baseline: one, incumbent: duplicate, candidate: one, hasIncumbent: true},
	} {
		t.Run(test.name+" duplicate", func(t *testing.T) {
			_, err := evaluationComparison(
				test.baseline,
				test.incumbent,
				test.candidate,
				test.hasIncumbent,
			)
			if err == nil || !strings.Contains(err.Error(), test.name) {
				t.Fatalf("duplicate error = %v", err)
			}
		})
	}
	if _, err := evaluationComparison(one, one, one, true); err != nil {
		t.Fatalf("valid reports refused: %v", err)
	}
}

func TestEvaluateRankingModelAppliesFinalHostCrowdingToBothArms(t *testing.T) {
	results := make([]searchcore.Result, 12)
	for index := range results {
		results[index] = searchcore.Result{
			URL:   fmt.Sprintf("https://crowded.example/%d", index),
			Host:  "crowded.example",
			Score: float64(len(results) - index),
		}
	}
	results[len(results)-1].URL = "https://other.example/document"
	results[len(results)-1].Host = "other.example"
	comparison, err := evaluateRankingModel(
		t.Context(),
		&scriptedSearcher{},
		trainedRankingModel{},
		[]queryDataset{{
			judgment: searcheval.CanonicalJudgment{
				Query:            "crowded",
				QueryCluster:     "crowded",
				RelevantClusters: map[string]int{},
			},
			request: searchcore.Request{Query: "crowded"},
			results: results,
		}},
		rankingEvaluationConfig{},
	)
	if err != nil {
		t.Fatalf("evaluateRankingModel: %v", err)
	}
	if comparison.Baseline.Metrics.UniqueRegistrableDomainCoverage != 0.2 ||
		comparison.Candidate.Metrics.UniqueRegistrableDomainCoverage != 0.2 {
		t.Fatalf("diversity metrics = %+v", comparison)
	}
}

func TestEvaluateRankingModelMeasuresBothArms(t *testing.T) {
	times := []time.Time{
		time.Unix(0, 0),
		time.Unix(0, int64(time.Millisecond)),
		time.Unix(0, int64(2*time.Millisecond)),
		time.Unix(0, int64(5*time.Millisecond)),
	}
	index := 0
	dataset := queryDataset{
		judgment: searcheval.CanonicalJudgment{
			Query: "query", QueryCluster: "query", RelevantClusters: map[string]int{},
		},
		request: searchcore.Request{Query: "query"},
		results: []searchcore.Result{{URL: "https://example.test/", Score: 1}},
	}
	comparison, err := evaluateRankingModel(
		t.Context(),
		&scriptedSearcher{},
		trainedRankingModel{},
		[]queryDataset{dataset},
		rankingEvaluationConfig{clock: func() time.Time {
			at := times[index]
			index++

			return at
		}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if comparison.Baseline.Metrics.RerankLatencyP95 != time.Millisecond ||
		comparison.Candidate.Metrics.RerankLatencyP95 != 3*time.Millisecond ||
		comparison.Baseline.Metrics.PeerResourcesMeasured ||
		comparison.Candidate.Metrics.PeerResourcesMeasured {
		t.Fatalf("latencies = %+v", comparison)
	}
}

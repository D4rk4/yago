package rankingtrain

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searcheval"
)

type depthRankingSource struct {
	serving      []searchcore.Result
	deep         []searchcore.Result
	failureDepth int
	failures     []searchcore.PartialFailure
	requests     []int
}

func (source *depthRankingSource) Search(
	_ context.Context,
	request searchcore.Request,
) (searchcore.Response, error) {
	source.requests = append(source.requests, request.Limit)
	results := source.serving
	if request.Limit == MaximumCandidatesPerQuery {
		results = source.deep
	}

	response := searchcore.Response{Results: results}
	if source.failureDepth == 0 || source.failureDepth == request.Limit {
		response.PartialFailures = source.failures
	}

	return response, nil
}

func TestDeepRetrievalDistinguishesCompleteAndUnavailable(t *testing.T) {
	for _, test := range []struct {
		name         string
		failureDepth int
		failures     []searchcore.PartialFailure
		deep         []searchcore.Result
		wantErr      bool
	}{
		{name: "empty complete"},
		{name: "deep candidate without identity", deep: []searchcore.Result{{}}, wantErr: true},
		{name: "query diagnosis", failures: []searchcore.PartialFailure{{
			Source: searchcore.PartialFailureSourceQueryShape,
		}}},
		{
			name: "serving source lost", failureDepth: ModelCandidateWindow,
			failures: []searchcore.PartialFailure{{Source: searchcore.PartialFailureSourceLocalSearch}},
			wantErr:  true,
		},
		{
			name: "deep source lost", failureDepth: MaximumCandidatesPerQuery,
			failures: []searchcore.PartialFailure{{Source: searchcore.PartialFailureSourceLocalSearch}},
			wantErr:  true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := &depthRankingSource{
				deep: test.deep, failureDepth: test.failureDepth, failures: test.failures,
			}
			datasets, err := retrieveCandidateDatasets(t.Context(), source,
				[]searcheval.Judgment{{Query: "synthetic"}})
			if err == nil {
				_, err = evaluateRankingModel(
					t.Context(),
					source,
					trainedRankingModel{},
					datasets,
					rankingEvaluationConfig{},
				)
			}
			if (err != nil) != test.wantErr {
				t.Fatalf("retrieval error = %v, want error %v", err, test.wantErr)
			}
		})
	}
}

func TestDeepRecallProtectsPromotionWithoutChangingServingMetrics(t *testing.T) {
	results := make([]searchcore.Result, MaximumCandidatesPerQuery)
	for index := range results {
		url := fmt.Sprintf("https://item-%03d.example/", index)
		results[index] = rankingFixtureResult(url, float64(len(results)-index), 0)
		results[index].Host = fmt.Sprintf("item-%03d.example", index)
	}
	serving := append([]searchcore.Result(nil), results[:ModelCandidateWindow]...)
	serving[0].SafetyRating = searchcore.SafetyExplicit
	serving[0].SpamRisk = 1
	deep := append([]searchcore.Result(nil), results...)
	deep[0], deep[1] = deep[1], deep[0]
	deep[160].SafetyRating = searchcore.SafetyExplicit
	deep[161].SpamRisk = 1
	judgment := searcheval.Judgment{
		Query: "synthetic", Relevant: map[string]int{results[150].URL: 3},
		Navigational: true, SliceNames: []string{"synthetic slice"},
	}
	source := &depthRankingSource{serving: serving, deep: deep}
	datasets, err := retrieveCandidateDatasets(t.Context(), source, []searcheval.Judgment{judgment})
	if err != nil {
		t.Fatal(err)
	}
	comparison, err := evaluateRankingModel(
		t.Context(), source, trainedRankingModel{}, datasets,
		rankingEvaluationConfig{clock: func() time.Time { return time.Unix(0, 0) }},
	)
	if err != nil {
		t.Fatal(err)
	}
	report := comparison.Baseline
	metrics := report.Metrics
	if metrics.NDCGAt10 != 0 || metrics.RecallAt100 != 0 || metrics.RecallAt200 != 1 ||
		metrics.NavigationalMRR != 1.0/151 || metrics.UnsafeErrors != 1 || metrics.SpamErrors != 1 ||
		metrics.UnsafeExposureAt10 <= 0 || metrics.SpamExposureAt10 <= 0 {
		t.Fatalf("serving and deep metrics = %+v", metrics)
	}
	if report.Slices["synthetic slice"] != metrics {
		t.Fatalf("slice metrics = %+v, want %+v", report.Slices["synthetic slice"], metrics)
	}
	lost := &depthRankingSource{
		serving: serving,
		deep:    append([]searchcore.Result(nil), deep[:150]...),
	}
	lostDatasets, err := retrieveCandidateDatasets(
		t.Context(),
		lost,
		[]searcheval.Judgment{judgment},
	)
	if err != nil {
		t.Fatal(err)
	}
	lostComparison, err := evaluateRankingModel(
		t.Context(), lost, trainedRankingModel{}, lostDatasets,
		rankingEvaluationConfig{clock: func() time.Time { return time.Unix(0, 0) }},
	)
	if err != nil {
		t.Fatal(err)
	}
	assertDeepRecallPromotion(t, report, lostComparison.Baseline)
	if len(source.requests) != 2 || source.requests[0] != ModelCandidateWindow ||
		source.requests[1] != MaximumCandidatesPerQuery {
		t.Fatalf("retrieval depths = %v", source.requests)
	}
}

type cancelledDeepSource struct{}

func (cancelledDeepSource) Search(
	ctx context.Context,
	request searchcore.Request,
) (searchcore.Response, error) {
	if request.Limit == MaximumCandidatesPerQuery {
		if err := ctx.Err(); err != nil {
			return searchcore.Response{}, fmt.Errorf("deep retrieval: %w", err)
		}
	}

	return searchcore.Response{}, nil
}

func TestDeepPassHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	datasets, err := retrieveCandidateDatasets(
		ctx,
		cancelledDeepSource{},
		[]searcheval.Judgment{{Query: "synthetic"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	clockCalls := 0
	_, err = evaluateRankingModel(
		ctx,
		cancelledDeepSource{},
		trainedRankingModel{},
		datasets,
		rankingEvaluationConfig{clock: func() time.Time {
			clockCalls++
			if clockCalls == 4 {
				cancel()
			}
			return time.Time{}
		}},
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("deep cancellation = %v", err)
	}
}

func TestDeepRankingUsesItsOwnClusterJudgments(t *testing.T) {
	serving := rankingFixtureResult("https://serving.example/", 2, 1)
	serving.ClusterID = "serving"
	deep := rankingFixtureResult("https://deep.example/", 1, 1)
	deep.ClusterID = "deep"
	judgment := searcheval.Judgment{
		Query: "synthetic", Relevant: map[string]int{serving.URL: 3, deep.URL: 3},
		Navigational: true,
	}
	unjudged := rankingFixtureResult("https://unjudged.example/", 2, 1)
	source := &depthRankingSource{
		serving: []searchcore.Result{serving}, deep: []searchcore.Result{unjudged, deep},
	}
	datasets, err := retrieveCandidateDatasets(t.Context(), source, []searcheval.Judgment{judgment})
	if err != nil {
		t.Fatal(err)
	}
	comparison, err := evaluateRankingModel(
		t.Context(),
		source,
		trainedRankingModel{},
		datasets,
		rankingEvaluationConfig{},
	)
	if err != nil {
		t.Fatal(err)
	}
	metrics := comparison.Baseline.Metrics
	if metrics.NDCGAt10 <= 0 || metrics.JudgedShareAt10 != 1 || metrics.RecallAt100 != 0.5 ||
		metrics.RecallAt200 != 0.5 || metrics.NavigationalMRR != 0.5 {
		t.Fatalf("separate cluster metrics = %+v", metrics)
	}
}

func assertDeepRecallPromotion(
	t *testing.T,
	baselineReport, candidateReport searcheval.EvaluationReport,
) {
	t.Helper()
	baselineQuery := baselineReport.Queries[0]
	candidateQuery := candidateReport.Queries[0]
	baselineQuery.ID, baselineQuery.QueryCluster, baselineQuery.NDCGAt10 = "second", "second", 0.5
	candidateQuery.ID, candidateQuery.QueryCluster, candidateQuery.NDCGAt10 = "second", "second", 0.6
	baselineReport.Queries[0].NDCGAt10 = 0.5
	candidateReport.Queries[0].NDCGAt10 = 0.6
	baselineReport.Queries = append(baselineReport.Queries, baselineQuery)
	candidateReport.Queries = append(candidateReport.Queries, candidateQuery)
	baselineReport.Slices = nil
	candidateReport.Slices = nil
	policy := searcheval.PromotionPolicy{
		BootstrapSamples:            100,
		Confidence:                  0.9,
		MinimumHeldoutQueryClusters: 2,
	}
	decision, err := searcheval.DecideHeldoutPromotion(baselineReport, candidateReport, policy)
	if err != nil || decision.Promote ||
		!strings.Contains(strings.Join(decision.Reasons, " "), "recall@200") {
		t.Fatalf("deep recall refusal = %+v, %v", decision, err)
	}
	if len(decision.Reasons) != 1 {
		t.Fatalf("unexpected refusal reasons = %v", decision.Reasons)
	}
	candidateReport.Metrics.RecallAt100 = baselineReport.Metrics.RecallAt100
	candidateReport.Metrics.RecallAt200 = baselineReport.Metrics.RecallAt200
	decision, err = searcheval.DecideHeldoutPromotion(baselineReport, candidateReport, policy)
	if err != nil || !decision.Promote {
		t.Fatalf("equal recall admission = %+v, %v", decision, err)
	}
	incumbent := baselineReport
	baselineReport.Metrics.RecallAt200 = 0
	candidateReport.Metrics.RecallAt200 = 0
	decision, err = searcheval.DecideHeldoutPromotionWithIncumbent(
		baselineReport,
		incumbent,
		candidateReport,
		policy,
	)
	if err != nil || decision.Promote ||
		!strings.Contains(
			strings.Join(decision.Reasons, " "),
			"active incumbent: recall@200 regressed",
		) {
		t.Fatalf("incumbent deep recall refusal = %+v, %v", decision, err)
	}
	candidateReport.Metrics.RecallAt200 = incumbent.Metrics.RecallAt200
	decision, err = searcheval.DecideHeldoutPromotionWithIncumbent(
		baselineReport,
		incumbent,
		candidateReport,
		policy,
	)
	if err != nil || !decision.Promote {
		t.Fatalf("incumbent equal recall admission = %+v, %v", decision, err)
	}
}

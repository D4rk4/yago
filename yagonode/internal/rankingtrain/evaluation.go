package rankingtrain

import (
	"context"
	"fmt"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/learnedrank"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searcheval"
)

type rankingEvaluationConfig struct {
	incumbent *trainedRankingModel
	clock     func() time.Time
}

func evaluateRankingModel(
	ctx context.Context,
	searcher searchcore.Searcher,
	model trainedRankingModel,
	datasets []queryDataset,
	config rankingEvaluationConfig,
) (EvaluationComparison, error) {
	clock := evaluationClock(config.clock)
	candidateRanker, candidateErr := evaluationRanker(model)
	incumbent := config.incumbent
	var incumbentRanker *learnedrank.Ranker
	var incumbentErr error
	if incumbent != nil {
		incumbentRanker, incumbentErr = evaluationRanker(*incumbent)
	}
	baseline := make([]searcheval.QueryMetrics, len(datasets))
	candidate := make([]searcheval.QueryMetrics, len(datasets))
	var active []searcheval.QueryMetrics
	if incumbent != nil {
		active = make([]searcheval.QueryMetrics, len(datasets))
	}
	for index, dataset := range datasets {
		baselineMetrics, activeMetrics, candidateMetrics, err := evaluateRankingQuery(
			ctx, searcher, dataset,
			rankingQueryEvaluation{
				candidate: candidateRanker, candidateErr: candidateErr,
				incumbent: incumbentRanker, incumbentErr: incumbentErr, clock: clock,
			},
		)
		if err != nil {
			return EvaluationComparison{}, err
		}
		baseline[index], candidate[index] = baselineMetrics, candidateMetrics
		if incumbent != nil {
			active[index] = activeMetrics
		}
	}

	return evaluationComparison(baseline, active, candidate, incumbent != nil)
}

type rankingQueryEvaluation struct {
	candidate    *learnedrank.Ranker
	candidateErr error
	incumbent    *learnedrank.Ranker
	incumbentErr error
	clock        func() time.Time
}

func evaluateRankingQuery(
	ctx context.Context,
	searcher searchcore.Searcher,
	dataset queryDataset,
	evaluation rankingQueryEvaluation,
) (searcheval.QueryMetrics, searcheval.QueryMetrics, searcheval.QueryMetrics, error) {
	if err := ctx.Err(); err != nil {
		return searcheval.QueryMetrics{}, searcheval.QueryMetrics{}, searcheval.QueryMetrics{},
			fmt.Errorf("evaluate ranking model: %w", err)
	}
	baseline := baselineObservation(dataset, evaluation.clock)
	var active searcheval.QueryObservation
	var err error
	if evaluation.incumbent != nil || evaluation.incumbentErr != nil {
		active, err = modelObservation(
			evaluation.incumbent, evaluation.incumbentErr, dataset, evaluation.clock,
			" with active incumbent",
		)
		if err != nil {
			return searcheval.QueryMetrics{}, searcheval.QueryMetrics{}, searcheval.QueryMetrics{}, err
		}
	}
	candidate, err := modelObservation(
		evaluation.candidate, evaluation.candidateErr, dataset, evaluation.clock, "",
	)
	if err != nil {
		return searcheval.QueryMetrics{}, searcheval.QueryMetrics{}, searcheval.QueryMetrics{}, err
	}
	baseline.Deep, active.Deep, candidate.Deep, err = evaluateDeepRanking(
		ctx, searcher, dataset, evaluation.candidate, evaluation.incumbent,
	)
	if err != nil {
		return searcheval.QueryMetrics{}, searcheval.QueryMetrics{}, searcheval.QueryMetrics{}, err
	}

	return measureRankingObservations(baseline, active, candidate, evaluation.incumbent != nil)
}

func modelObservation(
	ranker *learnedrank.Ranker,
	rankerErr error,
	dataset queryDataset,
	clock func() time.Time,
	role string,
) (searcheval.QueryObservation, error) {
	if rankerErr != nil {
		return searcheval.QueryObservation{}, fmt.Errorf(
			"rank query %q%s: %w", dataset.judgment.Query, role, rankerErr,
		)
	}
	observation, err := learnedObservation(ranker, dataset, clock)
	if err != nil {
		return searcheval.QueryObservation{}, fmt.Errorf(
			"rank query %q%s: %w", dataset.judgment.Query, role, err,
		)
	}

	return observation, nil
}

func measureRankingObservations(
	baseline, incumbent, candidate searcheval.QueryObservation,
	hasIncumbent bool,
) (searcheval.QueryMetrics, searcheval.QueryMetrics, searcheval.QueryMetrics, error) {
	var active searcheval.QueryMetrics
	var err error
	if hasIncumbent {
		active, err = searcheval.MeasureObservation(incumbent)
		if err != nil {
			return searcheval.QueryMetrics{}, active, searcheval.QueryMetrics{}, fmt.Errorf(
				"evaluate active incumbent ranking: %w", err,
			)
		}
	}
	baselineMetrics, err := searcheval.MeasureObservation(baseline)
	if err != nil {
		return baselineMetrics, active, searcheval.QueryMetrics{}, fmt.Errorf(
			"evaluate baseline ranking: %w",
			err,
		)
	}
	candidateMetrics, err := searcheval.MeasureObservation(candidate)
	if err != nil {
		return baselineMetrics, active, candidateMetrics, fmt.Errorf(
			"evaluate candidate ranking: %w",
			err,
		)
	}

	return baselineMetrics, active, candidateMetrics, nil
}

func evaluationClock(clock func() time.Time) func() time.Time {
	if clock != nil {
		return clock
	}

	return time.Now
}

func baselineObservation(
	dataset queryDataset,
	clock func() time.Time,
) searcheval.QueryObservation {
	started := clock()
	results := searchcore.FinalizeRanking(
		searchcore.Response{Results: cloneSearchResults(dataset.results)},
		dataset.request,
	).Results

	return rankedObservation(dataset, results, max(clock().Sub(started), 0))
}

func learnedObservation(
	ranker *learnedrank.Ranker,
	dataset queryDataset,
	clock func() time.Time,
) (searcheval.QueryObservation, error) {
	started := clock()
	outcome, err := ranker.Rerank(dataset.request, dataset.results)
	if err != nil {
		return searcheval.QueryObservation{}, fmt.Errorf("apply evaluation model: %w", err)
	}
	results := searchcore.FinalizeRanking(
		searchcore.Response{Results: outcome.Results}, dataset.request,
	).Results

	return rankedObservation(dataset, results, max(clock().Sub(started), 0)), nil
}

func rankedObservation(
	dataset queryDataset,
	results []searchcore.Result,
	latency time.Duration,
) searcheval.QueryObservation {
	return searcheval.QueryObservation{
		ID:            dataset.judgment.Query,
		Judgment:      dataset.judgment,
		Candidates:    canonicalRankedCandidates(results),
		RerankLatency: latency,
	}
}

func evaluationComparison(
	baseline []searcheval.QueryMetrics,
	incumbent []searcheval.QueryMetrics,
	candidate []searcheval.QueryMetrics,
	hasIncumbent bool,
) (EvaluationComparison, error) {
	comparison := EvaluationComparison{}
	if hasIncumbent {
		incumbentReport, incumbentErr := searcheval.EvaluateQueryMetrics(incumbent)
		if incumbentErr != nil {
			return EvaluationComparison{}, fmt.Errorf(
				"evaluate active incumbent ranking: %w",
				incumbentErr,
			)
		}
		comparison.Incumbent = &incumbentReport
	}
	baselineReport, err := searcheval.EvaluateQueryMetrics(baseline)
	if err != nil {
		return EvaluationComparison{}, fmt.Errorf("evaluate baseline ranking: %w", err)
	}
	candidateReport, err := searcheval.EvaluateQueryMetrics(candidate)
	if err != nil {
		return EvaluationComparison{}, fmt.Errorf("evaluate candidate ranking: %w", err)
	}

	comparison.Baseline = baselineReport
	comparison.Candidate = candidateReport

	return comparison, nil
}

func evaluationRanker(model trainedRankingModel) (*learnedrank.Ranker, error) {
	return newEvaluationRanker(model, ModelCandidateWindow, (*learnedrank.Ranker).Activate)
}

func newEvaluationRanker(
	model trainedRankingModel,
	window int,
	activate func(*learnedrank.Ranker, learnedrank.Snapshot) error,
) (*learnedrank.Ranker, error) {
	ranker, err := learnedrank.NewRanker(window)
	if err != nil {
		return nil, fmt.Errorf("create evaluation ranker: %w", err)
	}
	if model.family == "" {
		return ranker, nil
	}
	snapshot, err := model.snapshot()
	if err != nil {
		return nil, err
	}
	if err := activate(ranker, snapshot); err != nil {
		return nil, fmt.Errorf("activate evaluation model: %w", err)
	}

	return ranker, nil
}

func canonicalRankedCandidates(results []searchcore.Result) []searcheval.RankedCandidate {
	candidates := make([]searcheval.RankedCandidate, len(results))
	for index, result := range results {
		candidates[index] = canonicalRankedCandidate(result, rankingCandidateIdentity(result))
	}

	return candidates
}

func cloneSearchResults(results []searchcore.Result) []searchcore.Result {
	return append([]searchcore.Result(nil), results...)
}

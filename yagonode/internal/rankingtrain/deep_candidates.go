package rankingtrain

import (
	"context"
	"fmt"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/learnedrank"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searcheval"
)

func retrieveRankingCandidates(
	ctx context.Context,
	searcher searchcore.Searcher,
	request searchcore.Request,
) ([]searchcore.Result, error) {
	response, err := searcher.Search(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("retrieve ranking candidates: %w", err)
	}
	if response.LostSourceFailures() != 0 {
		return nil, fmt.Errorf("ranking candidate retrieval is incomplete")
	}

	return response.Results[:min(len(response.Results), request.Limit)], nil
}

func retrieveDeepDataset(
	ctx context.Context,
	searcher searchcore.Searcher,
	serving queryDataset,
) (queryDataset, error) {
	request := serving.request
	request.Limit = MaximumCandidatesPerQuery
	request.RankingFeatures = true
	results, err := retrieveRankingCandidates(ctx, searcher, request)
	if err != nil {
		return queryDataset{}, err
	}
	judgment, err := canonicalJudgmentForResults(serving.grading, results)
	if err != nil {
		return queryDataset{}, err
	}

	return queryDataset{judgment: judgment, request: request, results: results}, nil
}

func evaluateDeepRanking(
	ctx context.Context,
	searcher searchcore.Searcher,
	serving queryDataset,
	candidate *learnedrank.Ranker,
	incumbent *learnedrank.Ranker,
) (*searcheval.DeepRanking, *searcheval.DeepRanking, *searcheval.DeepRanking, error) {
	deep, err := retrieveDeepDataset(ctx, searcher, serving)
	if err != nil {
		return nil, nil, nil, fmt.Errorf(
			"retrieve deep candidates for query %q: %w",
			serving.judgment.Query,
			err,
		)
	}
	clock := func() time.Time { return time.Time{} }
	baseline := deepRanking(baselineObservation(deep, clock))
	var active *searcheval.DeepRanking
	if incumbent != nil {
		observation, rankErr := learnedObservation(incumbent, deep, clock)
		if rankErr != nil {
			return nil, nil, nil, fmt.Errorf(
				"rank deep query %q with active incumbent: %w",
				serving.judgment.Query,
				rankErr,
			)
		}
		active = deepRanking(observation)
	}
	observation, err := learnedObservation(candidate, deep, clock)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("rank deep query %q: %w", serving.judgment.Query, err)
	}

	return baseline, active, deepRanking(observation), nil
}

func deepRanking(observation searcheval.QueryObservation) *searcheval.DeepRanking {
	return &searcheval.DeepRanking{
		Judgment: observation.Judgment, Candidates: observation.Candidates,
	}
}

func canonicalJudgmentForResults(
	judgment gradedJudgment,
	results []searchcore.Result,
) (searcheval.CanonicalJudgment, error) {
	urlIdentity := make(map[string]string, len(results)*2)
	for _, result := range results {
		identity := rankingCandidateIdentity(result)
		if identity == "" {
			return searcheval.CanonicalJudgment{}, fmt.Errorf(
				"search result has no URL or cluster identity",
			)
		}
		urlIdentity[result.URL] = identity
		if result.RepresentativeURL != "" {
			urlIdentity[result.RepresentativeURL] = identity
		}
	}
	queryCluster := judgment.queryCluster
	if queryCluster == "" {
		queryCluster = canonicalQueryCluster(judgment.query)
	}

	return searcheval.CanonicalJudgment{
		Query:            judgment.query,
		QueryCluster:     queryCluster,
		ObservedAt:       judgment.observedAt,
		RelevantClusters: canonicalRelevantClusters(judgment.relevant, urlIdentity),
		ClusterIntents:   canonicalClusterIntents(judgment.clusterIntents, urlIdentity),
		Navigational:     judgment.navigational,
		SliceNames:       append([]string(nil), judgment.sliceNames...),
	}, nil
}

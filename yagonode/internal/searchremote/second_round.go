package searchremote

import (
	"context"
	"slices"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

const secondRoundRowTarget = 10

func (s searcher) secondRoundJobs(
	ctx context.Context,
	req searchcore.Request,
	plan secondaryRetrievalPlan,
) ([]peerSearchJob, []searchcore.PartialFailure) {
	returned := returnedURLs(plan.primaryResults)
	if len(plan.exactTerms) < 2 || len(returned) >= secondRoundRowTarget {
		return nil, nil
	}
	retrieval, failures := s.secondaryRetrieval(ctx, req, plan)
	retrieval.urls = limitSecondaryURLs(req, slices.DeleteFunc(
		retrieval.urls,
		func(url yagomodel.Hash) bool {
			_, found := returned[url]

			return found
		},
	))

	return secondarySearchJobs(retrieval, s.networkName, s.perPeerTimeout), failures
}

func returnedURLs(results []peerSearchResult) map[yagomodel.Hash]struct{} {
	returned := make(map[yagomodel.Hash]struct{})
	for _, result := range results {
		for _, row := range result.response.Resources {
			if hash, err := row.URLHash(); err == nil {
				returned[yagomodel.Hash(hash)] = struct{}{}
			}
		}
	}

	return returned
}

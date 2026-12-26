package yagonode

import (
	"context"
	"fmt"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/crawlresults"
	"github.com/D4rk4/yago/yagonode/internal/recrawlfrontier"
)

type observedRecrawlFetchRecorder struct {
	*recrawlfrontier.Frontier
}

func (r observedRecrawlFetchRecorder) RecordObservedFetches(
	ctx context.Context,
	fetches []crawlresults.ObservedFetch,
	unchanged bool,
) error {
	if err := r.Frontier.RecordObservedFetches(
		ctx, observedRecrawlFetches(fetches, unchanged),
	); err != nil {
		return fmt.Errorf("record observed recrawl fetches: %w", err)
	}
	return nil
}

func observedRecrawlFetches(
	fetches []crawlresults.ObservedFetch,
	unchanged bool,
) recrawlfrontier.ObservedFetches {
	request := recrawlfrontier.ObservedFetches{Unchanged: unchanged}
	profiles := make([]yagocrawlcontract.CrawlProfile, 0, len(fetches))
	for _, fetch := range fetches {
		request.URLs = append(request.URLs, fetch.URL)
		request.ProfileHandles = append(request.ProfileHandles, fetch.ProfileHandle)
		request.FetchedAt = append(request.FetchedAt, fetch.FetchedAt)
		request.SourceModifiedAt = append(request.SourceModifiedAt, fetch.SourceModifiedAt)
		request.Observations = append(request.Observations, fetch.Observation)
		if fetch.Profile != nil {
			profiles = append(profiles, *fetch.Profile)
		}
	}
	if len(profiles) == len(fetches) {
		request.Profiles = profiles
	}

	return request
}

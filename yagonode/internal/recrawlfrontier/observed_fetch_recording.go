package recrawlfrontier

import (
	"context"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/observationorder"
)

type ObservedFetches struct {
	URLs              []string
	ProfileHandles    []string
	Profiles          []yagocrawlcontract.CrawlProfile
	FetchedAt         []time.Time
	SourceModifiedAt  []time.Time
	Observations      []observationorder.Observation
	ValidatorBindings []*ValidatorBinding
	Unchanged         bool
}

func (f *Frontier) RecordObservedFetches(ctx context.Context, fetches ObservedFetches) error {
	validators, err := validatorChanges(fetches)
	if err != nil {
		return err
	}
	times := fetchBatchTimes{
		fetched: fetches.FetchedAt, sourceModified: fetches.SourceModifiedAt,
		observations: fetches.Observations, validators: validators,
	}
	if fetches.Profiles != nil {
		return f.recordProfileFetches(ctx, fetches.URLs, fetches.Profiles, times, fetches.Unchanged)
	}

	return f.recordFetchesWithSourceModified(
		ctx, fetches.URLs, fetches.ProfileHandles, times, fetches.Unchanged,
	)
}

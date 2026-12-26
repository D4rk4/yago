package recrawlfrontier

import (
	"context"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/observationorder"
)

type fetchBatchTimes struct {
	fetched        []time.Time
	sourceModified []time.Time
	observations   []observationorder.Observation
	validators     []validatorChange
}

func (f *Frontier) RecordUnchangedProfileFetches(
	ctx context.Context,
	urls []string,
	profiles []yagocrawlcontract.CrawlProfile,
	fetchedAt, sourceModifiedAt []time.Time,
) error {
	return f.recordProfileFetches(
		ctx,
		urls,
		profiles,
		fetchBatchTimes{fetched: fetchedAt, sourceModified: sourceModifiedAt},
		true,
	)
}

func (f *Frontier) RecordUnchangedFetches(
	ctx context.Context,
	urls, profileHandles []string,
	fetchedAt, sourceModifiedAt []time.Time,
) error {
	return f.recordFetchesWithSourceModified(
		ctx,
		urls,
		profileHandles,
		fetchBatchTimes{fetched: fetchedAt, sourceModified: sourceModifiedAt},
		true,
	)
}

package crawlresults

import (
	"context"

	"github.com/D4rk4/yago/yagocrawlcontract"
)

type validatedFetchRecorder interface {
	RecordValidatedFetches(context.Context, []ObservedFetch, bool) error
}

func (c *IngestConsumer) validatorsRecordedWithSchedule(delivery IngestDelivery) bool {
	_, validated := c.recorder.(validatedFetchRecorder)

	return validated && recrawlSchedulable(delivery.Batch)
}

func recrawlSchedulable(batch yagocrawlcontract.IngestBatch) bool {
	return batch.SourceURL != "" && hasDocument(batch.Document) &&
		!batch.Document.FetchedAt.IsZero()
}

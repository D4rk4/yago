package crawlresults

import (
	"context"
	"fmt"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func (c *IngestConsumer) admitRedirectSource(ctx context.Context, delivery IngestDelivery) bool {
	if delivery.Batch.RedirectSourceURL == "" {
		return true
	}
	if err := documentstore.ValidateDocumentLineageURL(
		delivery.Batch.RedirectSourceURL,
	); err != nil {
		c.redeliver(ctx, delivery, delivery.Batch.SourceURL, "document lineage reservation",
			fmt.Errorf("reserve ingest document lineages: %w", err))

		return false
	}

	return true
}

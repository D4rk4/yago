package crawlresults

import (
	"context"
	"strings"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func qualityGateDocument(batch yagocrawlcontract.IngestBatch) bool {
	return !batch.Removed && batch.NotModified == nil && hasDocument(batch.Document) &&
		webPageContentType(batch.Document.ContentType)
}

func (c *IngestConsumer) admitQuality(ctx context.Context, delivery *IngestDelivery) bool {
	batch := delivery.Batch
	rule := c.qualityRejectionRule(batch)
	if rule == "empty" && hasPageMetadata(batch.Document) {
		delivery.emptyPage = true
		return true
	}
	if rule != "" {
		c.rejectLowQuality(ctx, *delivery, rule)
		return false
	}
	delivery.textPage = c.quality != nil && qualityGateDocument(batch)
	return true
}

func hasPageMetadata(document yagocrawlcontract.DocumentIngest) bool {
	if strings.TrimSpace(document.Title) != "" {
		return true
	}
	for _, heading := range document.Headings {
		if strings.TrimSpace(heading) != "" {
			return true
		}
	}
	for _, image := range document.Images {
		if strings.TrimSpace(image.URL) != "" || strings.TrimSpace(image.AltText) != "" {
			return true
		}
	}
	return false
}

func preservesText(full, empty IngestDelivery) bool {
	return full.textPage && empty.emptyPage &&
		documentIdentity(full.Batch.Document) == documentIdentity(empty.Batch.Document)
}

func documentIdentity(document yagocrawlcontract.DocumentIngest) string {
	if document.NormalizedURL != "" {
		return document.NormalizedURL
	}
	return document.CanonicalURL
}

func (c *IngestConsumer) recordEmptyRefusals(ctx context.Context, deliveries []*IngestDelivery) {
	for _, delivery := range deliveries {
		c.recordQualityRefusal(ctx, *delivery, "empty")
	}
}

func (c *IngestConsumer) skipProtectedDocument(
	ctx context.Context,
	delivery IngestDelivery,
	reservation documentstore.DocumentLineageReservation,
) bool {
	return len(c.preserveTextOnEmptyPage(ctx, []IngestDelivery{delivery})) == 0 ||
		c.absorbComparedDocument(ctx, delivery, reservation)
}

func (c *IngestConsumer) preserveTextOnEmptyPage(
	ctx context.Context,
	deliveries []IngestDelivery,
) []IngestDelivery {
	kept := deliveries[:0]
	for _, delivery := range deliveries {
		if !delivery.emptyPage || c.documents == nil {
			kept = append(kept, delivery)
			continue
		}
		document := delivery.Batch.Document
		directory, ok := c.documents.(documentstore.DocumentDirectory)
		if !ok {
			c.rejectLowQuality(ctx, delivery, "empty")
			continue
		}
		previous, found, err := directory.Document(ctx, documentIdentity(document))
		if err != nil {
			c.redeliver(ctx, delivery, delivery.Batch.SourceURL, "document lookup", err)
			continue
		}
		if found && c.quality(previous.ExtractedText) != "empty" {
			c.rejectLowQuality(ctx, delivery, "empty")
			continue
		}
		kept = append(kept, delivery)
	}
	return kept
}

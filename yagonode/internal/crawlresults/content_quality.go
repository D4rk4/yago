package crawlresults

import (
	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/contentprior"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func (c *IngestConsumer) prepareDocument(
	delivery *IngestDelivery,
	document yagocrawlcontract.DocumentIngest,
) documentstore.Document {
	evidence := contentprior.Analyze(document.ExtractedText)
	delivery.qualityEvidence = &evidence
	return documentFromIngestWithEvidence(document, c.safety, evidence)
}

func clearRefusedQualityEvidence(delivery *IngestDelivery, receipt documentstore.Receipt) {
	if receipt.Rejected > 0 {
		delivery.qualityEvidence = nil
	}
}

func clearGroupRefusedQualityEvidence(deliveries []IngestDelivery, receipt documentstore.Receipt) {
	if receipt.Rejected > 0 {
		clearRejectedQualityEvidence(deliveries, receipt.CommittedDocuments)
	}
}

func clearRejectedQualityEvidence(deliveries []IngestDelivery, committed []documentstore.Document) {
	accepted := make(map[string]struct{}, len(committed))
	for _, document := range committed {
		accepted[document.NormalizedURL] = struct{}{}
	}
	for index := range deliveries {
		document := deliveries[index].Batch.Document
		_, normalized := accepted[document.NormalizedURL]
		_, canonical := accepted[document.CanonicalURL]
		if !normalized && !canonical {
			deliveries[index].qualityEvidence = nil
		}
	}
}

func storedContentQuality(evidence contentprior.Evidence) documentstore.ContentQualityEvidence {
	return documentstore.ContentQualityEvidence{
		Known:                evidence.Known,
		Score:                evidence.Score,
		FunctionWordFraction: evidence.FunctionWordFraction,
		SymbolFraction:       evidence.SymbolFraction,
		AlphabeticFraction:   evidence.AlphabeticFraction,
		UniqueTokenFraction:  evidence.UniqueTokenFraction,
		SpamRisk:             evidence.SpamRisk,
	}
}

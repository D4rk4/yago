package yagonode

import (
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
)

func runtimeRedirectBatch(url, observation string, at time.Time) yagocrawlcontract.IngestBatch {
	return yagocrawlcontract.IngestBatch{
		SourceURL: url, ObservationID: observation, ObservedAt: at,
		Document: yagocrawlcontract.DocumentIngest{
			NormalizedURL: url, CanonicalURL: url, ExtractedText: "Synthetic page text",
			ContentHash: "sha256:" + observation, FetchedAt: at,
			ExtractionGeneration: yagocrawlcontract.CurrentExtractionGeneration,
		},
	}
}

package crawlresults

import (
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
)

type ResponseValidatorObservation struct {
	SourceURL            string
	Redirected           bool
	NormalizedURL        string
	CanonicalURL         string
	ContentHash          string
	ExtractionGeneration uint64
	ObservedAt           time.Time
	ResponseValidators   *yagocrawlcontract.HTTPValidators
}

type NotModifiedObservation struct {
	SourceURL          string
	ProfileHandle      string
	ObservedAt         time.Time
	SourceModifiedAt   time.Time
	Revision           yagocrawlcontract.DocumentRevision
	ResponseValidators *yagocrawlcontract.HTTPValidators
}

func responseValidatorObservation(
	batch yagocrawlcontract.IngestBatch,
) ResponseValidatorObservation {
	return ResponseValidatorObservation{
		SourceURL:            recrawlScheduleURL(batch),
		Redirected:           redirectObservationURL(batch) != "",
		NormalizedURL:        batch.Document.NormalizedURL,
		CanonicalURL:         batch.Document.CanonicalURL,
		ContentHash:          batch.Document.ContentHash,
		ExtractionGeneration: batch.Document.ExtractionGeneration,
		ObservedAt:           batch.ObservedAt,
		ResponseValidators:   copyHTTPValidators(batch.ResponseValidators),
	}
}

func notModifiedObservation(batch yagocrawlcontract.IngestBatch) NotModifiedObservation {
	return NotModifiedObservation{
		SourceURL:          batch.SourceURL,
		ProfileHandle:      batch.ProfileHandle,
		ObservedAt:         batch.ObservedAt,
		SourceModifiedAt:   batch.SourceModifiedAt,
		Revision:           batch.NotModified.Revision,
		ResponseValidators: copyHTTPValidators(batch.ResponseValidators),
	}
}

func copyHTTPValidators(
	validators *yagocrawlcontract.HTTPValidators,
) *yagocrawlcontract.HTTPValidators {
	if validators == nil {
		return nil
	}
	copied := *validators

	return &copied
}

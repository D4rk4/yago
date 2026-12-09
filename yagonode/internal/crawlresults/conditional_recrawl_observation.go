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
	ObservationID        string
	ResponseValidators   *yagocrawlcontract.HTTPValidators
}

type NotModifiedObservation struct {
	SourceURL          string
	ProfileHandle      string
	ObservedAt         time.Time
	ObservationID      string
	SourceModifiedAt   time.Time
	Revision           yagocrawlcontract.DocumentRevision
	ResponseValidators *yagocrawlcontract.HTTPValidators
	ProfileInterval    *time.Duration
}

func responseValidatorObservation(delivery IngestDelivery) (ResponseValidatorObservation, error) {
	batch := delivery.Batch
	identity, err := deliveryObservation(delivery)
	if err != nil {
		return ResponseValidatorObservation{}, err
	}
	return ResponseValidatorObservation{
		SourceURL:            recrawlScheduleURL(batch),
		Redirected:           redirectObservationURL(batch) != "",
		NormalizedURL:        batch.Document.NormalizedURL,
		CanonicalURL:         batch.Document.CanonicalURL,
		ContentHash:          batch.Document.ContentHash,
		ExtractionGeneration: batch.Document.ExtractionGeneration,
		ObservedAt:           identity.ObservedAt,
		ObservationID:        identity.ObservationID,
		ResponseValidators:   copyHTTPValidators(batch.ResponseValidators),
	}, nil
}

func notModifiedObservation(delivery IngestDelivery) (NotModifiedObservation, error) {
	batch := delivery.Batch
	identity, err := deliveryObservation(delivery)
	if err != nil {
		return NotModifiedObservation{}, err
	}
	return NotModifiedObservation{
		SourceURL:          batch.SourceURL,
		ProfileHandle:      batch.ProfileHandle,
		ObservedAt:         identity.ObservedAt,
		ObservationID:      identity.ObservationID,
		SourceModifiedAt:   batch.SourceModifiedAt,
		Revision:           batch.NotModified.Revision,
		ResponseValidators: copyHTTPValidators(batch.ResponseValidators),
	}, nil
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

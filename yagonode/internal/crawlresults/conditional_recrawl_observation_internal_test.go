package crawlresults

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
)

type capturedConditionalObservation struct {
	response    ResponseValidatorObservation
	notModified NotModifiedObservation
}

func (r *capturedConditionalObservation) RecordResponseValidators(
	_ context.Context,
	observation ResponseValidatorObservation,
) error {
	r.response = observation

	return nil
}

func (r *capturedConditionalObservation) RecordNotModifiedObservation(
	_ context.Context,
	observation NotModifiedObservation,
) (bool, error) {
	r.notModified = observation

	return true, nil
}

func TestConditionalRecorderReceivesOwnedValues(t *testing.T) {
	for _, test := range []struct {
		name       string
		validators *yagocrawlcontract.HTTPValidators
	}{
		{name: "absent"},
		{name: "present empty", validators: &yagocrawlcontract.HTTPValidators{}},
		{name: "present", validators: &yagocrawlcontract.HTTPValidators{
			ETag: `"original"`, LastModified: "Sun, 01 Nov 2026 09:00:00 GMT",
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			verifyConditionalRecorderValues(t, test.validators)
		})
	}
}

func verifyConditionalRecorderValues(t *testing.T, validators *yagocrawlcontract.HTTPValidators) {
	t.Helper()
	observedAt := time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)
	revision := yagocrawlcontract.DocumentRevision{
		ContentHash:          "sha256:stored",
		ExtractionGeneration: 2,
		FetchedAt:            observedAt.Add(-time.Hour),
	}
	batch := yagocrawlcontract.IngestBatch{
		SourceURL:          "https://example.org/source",
		ProfileHandle:      "profile",
		ObservedAt:         observedAt,
		SourceModifiedAt:   observedAt.Add(-2 * time.Hour),
		ResponseValidators: validators,
		NotModified:        &yagocrawlcontract.NotModifiedObservation{Revision: revision},
		Document: yagocrawlcontract.DocumentIngest{
			NormalizedURL:        "https://example.org/normalized",
			CanonicalURL:         "https://example.org/canonical",
			ContentHash:          "sha256:document",
			ExtractionGeneration: 3,
		},
	}
	recorder := &capturedConditionalObservation{}
	consumer := &IngestConsumer{conditional: recorder}
	consumer.recordResponseValidators(context.Background(), []IngestDelivery{{Batch: batch}})
	settlements := 0
	consumer.recordNotModified(context.Background(), IngestDelivery{
		Batch: batch,
		AckRecordedNotModified: func(context.Context) error {
			settlements++
			return nil
		},
	})
	response := recorder.response
	if response.SourceURL != batch.SourceURL ||
		response.NormalizedURL != batch.Document.NormalizedURL ||
		response.CanonicalURL != batch.Document.CanonicalURL ||
		response.ContentHash != batch.Document.ContentHash ||
		response.ExtractionGeneration != batch.Document.ExtractionGeneration ||
		!response.ObservedAt.Equal(observedAt) {
		t.Fatalf("response observation = %#v", response)
	}
	unchanged := recorder.notModified
	if unchanged.SourceURL != batch.SourceURL || unchanged.ProfileHandle != batch.ProfileHandle ||
		!unchanged.ObservedAt.Equal(
			observedAt,
		) || !unchanged.SourceModifiedAt.Equal(batch.SourceModifiedAt) ||
		unchanged.Revision != revision || settlements != 1 {
		t.Fatalf("not-modified observation = %#v, settlements = %d", unchanged, settlements)
	}
	assertOwnedValidators(t, validators, response.ResponseValidators, unchanged.ResponseValidators)
	unchanged.Revision.ContentHash = "sha256:changed"
	if batch.NotModified.Revision != revision {
		t.Fatalf("input revision changed: %#v", batch.NotModified.Revision)
	}
}

func TestConditionalRecorderRefusesUnencodableFallbackIdentity(t *testing.T) {
	recorder := &capturedConditionalObservation{}
	consumer := &IngestConsumer{conditional: recorder}
	batch := yagocrawlcontract.IngestBatch{
		SourceURL:   "https://example.test/page",
		NotModified: &yagocrawlcontract.NotModifiedObservation{},
		Document:    yagocrawlcontract.DocumentIngest{DateConfidence: math.NaN()},
	}
	acks, naks := 0, 0
	delivery := IngestDelivery{
		Batch: batch,
		Ack:   func(context.Context) error { acks++; return nil },
		Nak:   func(context.Context) error { naks++; return nil },
	}
	consumer.recordNotModified(t.Context(), delivery)
	consumer.recordResponseValidators(t.Context(), []IngestDelivery{delivery})
	if acks != 0 || naks != 1 || recorder.notModified.SourceURL != "" ||
		recorder.response.SourceURL != "" {
		t.Fatalf(
			"acks=%d naks=%d not-modified=%+v response=%+v",
			acks,
			naks,
			recorder.notModified,
			recorder.response,
		)
	}
}

func assertOwnedValidators(
	t *testing.T,
	original, response, unchanged *yagocrawlcontract.HTTPValidators,
) {
	t.Helper()
	if original == nil {
		if response != nil || unchanged != nil {
			t.Fatalf("absent validators became present: %#v %#v", response, unchanged)
		}
		return
	}
	if response == nil || unchanged == nil || *response != *original || *unchanged != *original ||
		response == original || unchanged == original || response == unchanged {
		t.Fatalf("validator copies = %#v %#v, original = %#v", response, unchanged, original)
	}
	before := *original
	response.ETag = `"changed"`
	if *original != before || *unchanged != before {
		t.Fatalf("validator mutation changed another value: %#v %#v", original, unchanged)
	}
}

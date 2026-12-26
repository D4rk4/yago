package crawlresults

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
)

type validatedFetchProbe struct {
	observedFetchProbe
	validated [][]ObservedFetch
}

func (p *validatedFetchProbe) RecordValidatedFetches(
	_ context.Context, fetches []ObservedFetch, unchanged bool,
) error {
	p.validated = append(p.validated, fetches)
	p.unchanged = unchanged

	return p.err
}

func requireValidators(t *testing.T, fetches []ObservedFetch, deliveries ...IngestDelivery) {
	t.Helper()
	for index, delivery := range deliveries {
		want, err := responseValidatorObservation(delivery)
		if err != nil || !reflect.DeepEqual(fetches[index].Validators, want) {
			t.Fatalf("validators = %+v, want %+v", fetches[index].Validators, want)
		}
	}
}

func TestValidatedFetchRecorderReceivesValidatorsWithTheSchedule(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	acks, naks := 0, 0
	first := scheduleValidatorDelivery("https://example.test/first", at, &acks, &naks)
	second := scheduleValidatorDelivery("https://example.test/second", at, &acks, &naks)
	for _, failed := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "failure"}[failed], func(t *testing.T) {
			acks, naks = 0, 0
			probe := &validatedFetchProbe{}
			if failed {
				probe.err = errors.New("synthetic schedule failure")
			}
			validators := &validatorOrderRecorder{}
			observer := &scheduleFailureObserver{}
			consumer := NewIngestConsumer(
				nil, nil, observationURLReceiver{}, observationPostingReceiver{},
			)
			consumer.Observe(observer)
			consumer.RecordFetches(probe)
			consumer.RecordConditionalRecrawl(validators)
			consumer.acknowledgeUnchangedRecrawls(t.Context(), []IngestDelivery{first, second})

			if len(probe.validated) != 1 || probe.calls != 0 || !probe.unchanged {
				t.Fatalf("combined = %d, separate = %d", len(probe.validated), probe.calls)
			}
			requireValidators(t, probe.validated[0], first, second)
			clears, failures := 0, 0
			if failed {
				clears, failures = 2, 1
			}
			if len(validators.calls) != 0 || len(validators.clears) != clears ||
				observer.failures != failures || acks != 2 || naks != 0 {
				t.Fatalf(
					"validator calls = %d, clears = %d, failures = %d, acks = %d, naks = %d",
					len(validators.calls), len(validators.clears), observer.failures, acks, naks,
				)
			}
		})
	}
}

func TestValidatedFetchRecorderLeavesUnscheduledValidatorsToTheirRecorder(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	acks, naks := 0, 0
	scheduled := scheduleValidatorDelivery("https://example.test/scheduled", at, &acks, &naks)
	missingURL, missingDocument, missingTime := scheduled, scheduled, scheduled
	missingURL.Batch.SourceURL = ""
	missingDocument.Batch.Document = yagocrawlcontract.DocumentIngest{}
	missingTime.Batch.Document.FetchedAt = time.Time{}
	validators := &validatorOrderRecorder{}
	consumer := &IngestConsumer{recorder: &validatedFetchProbe{}, conditional: validators}
	consumer.recordResponseValidators(
		t.Context(), []IngestDelivery{missingURL, scheduled, missingDocument, missingTime},
	)
	if len(validators.calls) != 3 {
		t.Fatalf("separate validator calls = %+v", validators.calls)
	}
}

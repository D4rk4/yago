package crawlresults

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/observationorder"
)

type rejectedFetchProbe struct {
	observedFetchProbe
	urls         []string
	observations []observationorder.Observation
}

func (p *rejectedFetchProbe) RecordRejectedFetch(
	_ context.Context, url string, _ time.Time, observation observationorder.Observation,
) error {
	p.urls = append(p.urls, url)
	p.observations = append(p.observations, observation)

	return p.err
}

func rejectingConsumer(recorder FetchRecorder) (*IngestConsumer, *scheduleFailureObserver) {
	observer := &scheduleFailureObserver{}
	consumer := NewIngestConsumer(nil, nil, observationURLReceiver{}, observationPostingReceiver{})
	consumer.Observe(observer)
	consumer.RecordFetches(recorder)
	consumer.GateQuality(func(string) string { return "too-few-words" })

	return consumer, observer
}

func rejectedDelivery(refused *int) IngestDelivery {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	delivery := unchangedDelivery("https://example.test/refused", "profile", at)
	delivery.Batch.Document.ExtractedText = "short"
	delivery.Batch.ObservedAt = at
	delivery.Batch.ObservationID = "observation"
	delivery.Reject = func(context.Context, string) error { *refused++; return nil }

	return delivery
}

func TestRejectedPageReachesTheRefreshSchedule(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "failure"}[failed], func(t *testing.T) {
			probe := &rejectedFetchProbe{}
			failures := 0
			if failed {
				probe.err = errors.New("synthetic schedule failure")
				failures = 1
			}
			consumer, observer := rejectingConsumer(probe)
			refused := 0
			delivery := rejectedDelivery(&refused)
			consumer.absorbGroup(t.Context(), []IngestDelivery{delivery})
			if len(probe.urls) != 1 || probe.urls[0] != delivery.Batch.SourceURL ||
				probe.observations[0].ObservationID != "observation" || probe.calls != 0 {
				t.Fatalf("rejected fetches = %v, accepted = %d", probe.urls, probe.calls)
			}
			if refused != 1 || observer.failures != failures {
				t.Fatalf("refused = %d, schedule failures = %d", refused, observer.failures)
			}
		})
	}
}

func TestRejectedPageWithoutAFetchTimeLeavesTheSchedule(t *testing.T) {
	probe := &rejectedFetchProbe{}
	consumer, observer := rejectingConsumer(probe)
	refused := 0
	delivery := rejectedDelivery(&refused)
	delivery.Batch.Document.FetchedAt = time.Time{}
	consumer.absorbGroup(t.Context(), []IngestDelivery{delivery})
	if len(probe.urls) != 0 || refused != 1 || observer.failures != 0 {
		t.Fatalf("fetches = %v, refused = %d", probe.urls, refused)
	}
}

func TestRejectedPageIsRefusedWithoutAScheduleRecorder(t *testing.T) {
	consumer, observer := rejectingConsumer(noopFetchRecorder{})
	refused := 0
	consumer.absorbGroup(t.Context(), []IngestDelivery{rejectedDelivery(&refused)})
	if refused != 1 || observer.failures != 0 {
		t.Fatalf("refused = %d, schedule failures = %d", refused, observer.failures)
	}
}

func TestAcceptedPageIsNotRecordedAsRejected(t *testing.T) {
	probe := &rejectedFetchProbe{}
	consumer, _ := rejectingConsumer(probe)
	refused := 0
	delivery := rejectedDelivery(&refused)
	delivery.Batch.Document = yagocrawlcontract.DocumentIngest{}
	if !consumer.passesGates(t.Context(), &delivery) || len(probe.urls) != 0 || refused != 0 {
		t.Fatalf("fetches = %v, refused = %d", probe.urls, refused)
	}
}

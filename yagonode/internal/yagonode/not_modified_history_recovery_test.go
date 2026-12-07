package yagonode

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/crawlresults"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const observationRecoveryBucket vault.Name = "crawl_url_observations"

type acceptedRecoveryNotModified struct{}

func (acceptedRecoveryNotModified) RecordResponseValidators(
	context.Context,
	crawlresults.ResponseValidatorObservation,
) error {
	return nil
}

func (acceptedRecoveryNotModified) RecordNotModifiedObservation(
	context.Context,
	crawlresults.NotModifiedObservation,
) (bool, error) {
	return true, nil
}

type observationRecoveryStream chan crawlresults.IngestDelivery

func (s observationRecoveryStream) Receive() <-chan crawlresults.IngestDelivery { return s }

type observationRecoveryRun struct {
	engine   *observationRecoveryEngine
	consumer *crawlresults.IngestConsumer
	stream   observationRecoveryStream
	settled  chan string
	page     yagocrawlcontract.IngestBatch
}

func openObservationRecoveryRun(t *testing.T) *observationRecoveryRun {
	t.Helper()
	storage, engine, err := openObservationRecoveryStorage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	history, err := crawlresults.OpenURLObservationHistory(storage)
	if err != nil {
		t.Fatal(err)
	}
	stream := make(observationRecoveryStream, 1)
	consumer := crawlresults.NewIngestConsumer(stream, nil, nil, nil)
	consumer.OrderObservations(history)
	consumer.RecordConditionalRecrawl(acceptedRecoveryNotModified{})
	return &observationRecoveryRun{
		engine: engine, consumer: consumer, stream: stream, settled: make(chan string, 1),
		page: yagocrawlcontract.IngestBatch{
			SourceURL: "https://example.test/first", ProfileHandle: "profile",
			ObservationID: "not-modified", ObservedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
			NotModified: &yagocrawlcontract.NotModifiedObservation{},
		},
	}
}

func (r *observationRecoveryRun) deliver(
	t *testing.T,
	batch yagocrawlcontract.IngestBatch,
	want string,
) {
	t.Helper()
	report := func(outcome string) func(context.Context) error {
		return func(context.Context) error { r.settled <- outcome; return nil }
	}
	r.stream <- crawlresults.IngestDelivery{
		Batch: batch, Ack: report("ack"), Nak: report("nak"),
		AckRecordedNotModified: report("recorded"),
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { r.consumer.Run(ctx); close(done) }()
	select {
	case got := <-r.settled:
		cancel()
		<-done
		if got != want {
			t.Fatalf("settlement = %q, want %q", got, want)
		}
	case <-time.After(5 * time.Second):
		cancel()
		<-done
		t.Fatal("delivery did not settle")
	}
}

func (r *observationRecoveryRun) records(t *testing.T) map[string][]byte {
	t.Helper()
	records := make(map[string][]byte)
	if err := r.engine.View(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket(observationRecoveryBucket).
			Scan(nil, func(key vault.Key, value []byte) (bool, error) {
				records[string(key)] = bytes.Clone(value)
				return true, nil
			})
	}); err != nil {
		t.Fatal(err)
	}
	return records
}

func (r *observationRecoveryRun) deliverUnrelated(t *testing.T) {
	t.Helper()
	r.deliver(t, yagocrawlcontract.IngestBatch{
		SourceURL: "https://example.test/other", ObservationID: "remove",
		ObservedAt: r.page.ObservedAt, Removed: true,
	}, "ack")
}

func TestNotModifiedHistoryRollbackDoesNotBlockOtherDeliveries(t *testing.T) {
	for _, failure := range []string{"callback", "collection length"} {
		t.Run(failure, func(t *testing.T) { checkObservationRollbackRecovery(t, failure) })
	}
}

func checkObservationRollbackRecovery(t *testing.T, failure string) {
	t.Helper()
	run := openObservationRecoveryRun(t)
	run.engine.rejectAfterWrite = failure == "callback"
	run.engine.rejectLength = failure == "collection length"
	run.deliver(t, run.page, "nak")
	run.engine.rejectAfterWrite = false
	run.engine.rejectLength = false
	if records := run.records(t); len(records) != 0 {
		t.Fatalf("rolled-back records = %v", records)
	}
	run.deliverUnrelated(t)
	run.deliver(t, run.page, "recorded")
	if records := run.records(t); len(records) != 2 {
		t.Fatalf("records after retry = %v", records)
	}
}

func TestNotModifiedHistoryUncertainCommitRetriesWithoutRewriting(t *testing.T) {
	run := openObservationRecoveryRun(t)
	run.engine.uncertainCommit = true
	run.deliver(t, run.page, "nak")
	before := run.records(t)
	if len(before) != 1 || run.engine.writes != 1 {
		t.Fatalf("committed records = %v, writes = %d", before, run.engine.writes)
	}
	run.deliverUnrelated(t)
	writes := run.engine.writes
	run.deliver(t, run.page, "recorded")
	after := run.records(t)
	if run.engine.writes != writes || len(after) != 2 {
		t.Fatalf("retry writes = %d, want %d; records = %v", run.engine.writes, writes, after)
	}
	for key, value := range before {
		if !bytes.Equal(after[key], value) {
			t.Fatal("retry changed committed history")
		}
	}
}

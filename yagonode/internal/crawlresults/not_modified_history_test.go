package crawlresults

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func notModifiedHistoryCandidate(
	t *testing.T,
	batch yagocrawlcontract.IngestBatch,
) observationCandidate {
	t.Helper()
	candidates, err := prepareObservationCandidates([]yagocrawlcontract.IngestBatch{batch}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return candidates[0]
}

func TestRecordedNotModifiedAdvancesBothObservationsAndPreservesRevision(t *testing.T) {
	history, _ := openCompletionHistory(t)
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	full := historyBatch("full", at)
	revision := &yagocrawlcontract.DocumentRevision{ContentHash: "sha256:page", FetchedAt: at}
	if err := history.CompleteAbsorbed(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{full},
		[]*yagocrawlcontract.DocumentRevision{revision},
	); err != nil {
		t.Fatal(err)
	}
	page := historyBatch("middle", at.Add(time.Hour))
	page.NotModified = &yagocrawlcontract.NotModifiedObservation{Revision: *revision}
	candidate := notModifiedHistoryCandidate(t, page)
	if err := history.recordNotModifiedEvidence(t.Context(), candidate); err != nil {
		t.Fatal(err)
	}
	stored, found, err := history.readObservation(t.Context(), page.SourceURL)
	if err != nil || !found || stored.AbsorbedRevision == nil ||
		*stored.AbsorbedRevision != *revision ||
		stored.ObservationID != page.ObservationID ||
		stored.Fingerprint != candidate.record.Fingerprint ||
		stored.Requested == nil ||
		stored.Requested.ObservationID != page.ObservationID ||
		stored.Requested.Fingerprint != candidate.record.Fingerprint {
		t.Fatalf("recorded history = %+v, present = %t, error = %v", stored, found, err)
	}
	for _, test := range []struct {
		name string
		id   string
		at   time.Time
		want observationDisposition
	}{
		{"older time", "later-id", page.ObservedAt.Add(-time.Second), observationSuperseded},
		{"equal time lower id", "a", page.ObservedAt, observationSuperseded},
		{"equal time higher id", "z", page.ObservedAt, observationApply},
		{"newer time", "a", page.ObservedAt.Add(time.Second), observationApply},
	} {
		t.Run(test.name, func(t *testing.T) {
			batch := historyBatch(test.id, test.at)
			batch.Document = yagocrawlcontract.DocumentIngest{
				NormalizedURL: batch.SourceURL,
				FetchedAt:     test.at,
			}
			got, err := history.Begin(t.Context(), []yagocrawlcontract.IngestBatch{batch})
			if err != nil || len(got) != 1 || got[0] != test.want {
				t.Fatalf("disposition = %v, error = %v, want %v", got, err, test.want)
			}
		})
	}
}

type notModifiedSideCase struct {
	name             string
	outer            time.Time
	requested        time.Time
	id               string
	requestedOnly    bool
	targetOnly       bool
	advanceTarget    bool
	advanceRequested bool
}

func TestRecordedNotModifiedAdvancesObservationSidesByTime(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, test := range []notModifiedSideCase{
		{name: "requested only", outer: at.Add(time.Second), requested: at.Add(-time.Second), id: "middle", advanceRequested: true},
		{name: "target only", outer: at.Add(-time.Second), requested: at.Add(time.Second), id: "middle", advanceTarget: true},
		{name: "equal target", outer: at, requested: at.Add(-time.Second), id: "z", advanceRequested: true},
		{name: "equal requested", outer: at.Add(-time.Second), requested: at, id: "z", advanceTarget: true},
		{name: "equal higher id", outer: at, requested: at, id: "z"},
		{name: "equal conflicting identity", outer: at, requested: at, id: "middle"},
		{name: "older both", outer: at.Add(time.Second), requested: at.Add(time.Second), id: "z"},
		{name: "newer both", outer: at.Add(-time.Second), requested: at.Add(-time.Second), id: "middle", advanceTarget: true, advanceRequested: true},
		{name: "missing target", outer: at.Add(time.Second), requested: at.Add(time.Second), id: "middle", requestedOnly: true, advanceTarget: true},
		{name: "missing requested", outer: at.Add(time.Second), id: "middle", targetOnly: true, advanceRequested: true},
	} {
		t.Run(test.name, func(t *testing.T) { checkNotModifiedObservationSides(t, at, test) })
	}
}

func checkNotModifiedObservationSides(t *testing.T, at time.Time, test notModifiedSideCase) {
	t.Helper()
	history, engine := openCompletionHistory(t)
	page := historyBatch(test.id, at)
	page.NotModified = &yagocrawlcontract.NotModifiedObservation{}
	current := urlObservationRecord{
		ObservedAt:         test.outer,
		ObservationID:      "middle",
		FingerprintVersion: observationFingerprintVersion,
		Fingerprint:        "different",
		AbsorbedRevision:   &yagocrawlcontract.DocumentRevision{ContentHash: "preserved"},
		RequestedOnly:      test.requestedOnly,
		TargetOnly:         test.targetOnly,
	}
	if !test.targetOnly {
		current.Requested = &urlObservationRecord{
			ObservedAt: test.requested, ObservationID: "middle",
			FingerprintVersion: observationFingerprintVersion, Fingerprint: "different",
		}
	}
	if err := history.vault.Update(t.Context(), func(tx *vault.Txn) error {
		return history.records.Put(tx, observationURLKey(page.SourceURL), current)
	}); err != nil {
		t.Fatal(err)
	}
	candidate := notModifiedHistoryCandidate(t, page)
	before := engine.puts
	if err := history.recordNotModifiedEvidence(t.Context(), candidate); err != nil {
		t.Fatal(err)
	}
	got, _, err := history.readObservation(t.Context(), page.SourceURL)
	if err != nil {
		t.Fatal(err)
	}
	if wrote := engine.puts > before; wrote != (test.advanceTarget || test.advanceRequested) {
		t.Fatalf("history write = %t", wrote)
	}
	want := current
	if test.advanceTarget {
		want = candidate.record
		want.AbsorbedRevision = current.AbsorbedRevision
		want.TargetOnly = !test.advanceRequested
		want.Requested = current.Requested
	}
	if test.advanceRequested {
		requested := candidate.record
		requested.AbsorbedRevision = nil
		want.Requested = &requested
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("history = %+v, want %+v", got, want)
	}
}

func TestRecordedNotModifiedWithoutHistoryUsesOnlySourceURL(t *testing.T) {
	history, _ := openCompletionHistory(t)
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	page := historyBatch("not-modified", at)
	page.RedirectSourceURL = "https://example.org/other"
	page.NotModified = &yagocrawlcontract.NotModifiedObservation{}
	if err := history.recordNotModifiedEvidence(
		t.Context(),
		notModifiedHistoryCandidate(t, page),
	); err != nil {
		t.Fatal(err)
	}
	got, found, err := history.readObservation(t.Context(), page.SourceURL)
	if err != nil || !found || got.ObservationID != page.ObservationID ||
		got.AbsorbedRevision != nil ||
		got.Requested == nil {
		t.Fatalf("source history = %+v, present = %t, error = %v", got, found, err)
	}
	if other, found, err := history.readObservation(
		t.Context(),
		page.RedirectSourceURL,
	); err != nil ||
		found {
		t.Fatalf("redirect source history = %+v, present = %t, error = %v", other, found, err)
	}
}

func TestRecordedNotModifiedHistoryReadFailureCanRetry(t *testing.T) {
	history, engine := openCompletionHistory(t)
	page := historyBatch("not-modified", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	page.NotModified = &yagocrawlcontract.NotModifiedObservation{}
	candidate := notModifiedHistoryCandidate(t, page)
	key := string(observationURLKey(page.SourceURL))
	engine.buckets[urlObservationBucket][key] = []byte("invalid record")
	if err := history.recordNotModifiedEvidence(t.Context(), candidate); err == nil {
		t.Fatal("invalid history was accepted")
	}
	if history.fault != nil || engine.puts != 0 {
		t.Fatalf("read failure fault = %v, writes = %d", history.fault, engine.puts)
	}
	delete(engine.buckets[urlObservationBucket], key)
	if err := history.recordNotModifiedEvidence(t.Context(), candidate); err != nil {
		t.Fatalf("retry after read failure = %v", err)
	}
	if got, found, err := history.readObservation(
		t.Context(),
		page.SourceURL,
	); err != nil || !found ||
		got.ObservationID != page.ObservationID {
		t.Fatalf("retried history = %+v, present = %t, error = %v", got, found, err)
	}
}

func TestRecordedNotModifiedDeliveryRedeliversWhenHistoryWriteFails(t *testing.T) {
	history, engine := openCompletionHistory(t)
	consumer := NewIngestConsumer(nil, nil, observationURLReceiver{}, observationPostingReceiver{})
	consumer.OrderObservations(history)
	consumer.RecordConditionalRecrawl(&capturedConditionalObservation{})
	page := historyBatch("not-modified", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	page.NotModified = &yagocrawlcontract.NotModifiedObservation{}
	acks, recorded, naks := 0, 0, 0
	delivery := IngestDelivery{
		Batch:                  page,
		Ack:                    func(context.Context) error { acks++; return nil },
		AckRecordedNotModified: func(context.Context) error { recorded++; return nil },
		Nak:                    func(context.Context) error { naks++; return nil },
	}
	engine.putErrBucket = urlObservationBucket
	consumer.absorb(t.Context(), delivery)
	if acks != 0 || recorded != 0 || naks != 1 {
		t.Fatalf("failed history: acks = %d, recorded = %d, naks = %d", acks, recorded, naks)
	}
	engine.putErrBucket = ""
	consumer.absorb(t.Context(), delivery)
	if acks != 0 || recorded != 1 || naks != 1 {
		t.Fatalf("retried history: acks = %d, recorded = %d, naks = %d", acks, recorded, naks)
	}
}

func TestRecordedNotModifiedHistoryRespectsFullIngestFault(t *testing.T) {
	history, engine := openCompletionHistory(t)
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	full := historyBatch("full", at)
	engine.putErrBucket = urlObservationBucket
	if err := history.Complete(t.Context(), []yagocrawlcontract.IngestBatch{full}); err == nil {
		t.Fatal("full-ingest history write failure was accepted")
	}
	fault := history.fault
	if fault == nil {
		t.Fatal("full-ingest history did not retain its fault")
	}
	engine.putErrBucket = ""
	page := historyBatch("not-modified", at.Add(time.Hour))
	page.NotModified = &yagocrawlcontract.NotModifiedObservation{}
	before := engine.puts
	if err := history.recordNotModifiedEvidence(
		t.Context(),
		notModifiedHistoryCandidate(t, page),
	); !errors.Is(
		err,
		fault,
	) {
		t.Fatalf("not-modified history error = %v, want %v", err, fault)
	}
	if engine.puts != before {
		t.Fatalf(
			"not-modified history wrote after full-ingest fault: %d writes",
			engine.puts-before,
		)
	}
}

func TestRecordedNotModifiedHistoryWriteFailureLeavesHistoryUsable(t *testing.T) {
	history, engine := openCompletionHistory(t)
	page := historyBatch("not-modified", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	page.NotModified = &yagocrawlcontract.NotModifiedObservation{}
	candidate := notModifiedHistoryCandidate(t, page)
	engine.putErrBucket = urlObservationBucket
	if err := history.recordNotModifiedEvidence(t.Context(), candidate); err == nil {
		t.Fatal("history write failure was accepted")
	}
	engine.putErrBucket = ""
	other := historyBatch("other", page.ObservedAt)
	other.SourceURL = "https://example.test/other"
	if err := history.Complete(t.Context(), []yagocrawlcontract.IngestBatch{other}); err != nil {
		t.Fatalf("unrelated history after write failure = %v", err)
	}
	if err := history.recordNotModifiedEvidence(t.Context(), candidate); err != nil {
		t.Fatalf("retry after write failure = %v", err)
	}
	if got, found, err := history.readObservation(t.Context(), page.SourceURL); err != nil ||
		!found || got.ObservationID != page.ObservationID {
		t.Fatalf("retried history = %+v, present = %t, error = %v", got, found, err)
	}
}

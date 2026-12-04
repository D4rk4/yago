package crawlresults

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/memvault"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func redirectHistoryBatch(source, target, id string, at time.Time) yagocrawlcontract.IngestBatch {
	return yagocrawlcontract.IngestBatch{
		SourceURL: target, RedirectSourceURL: source, ObservationID: id, ObservedAt: at,
		Document: yagocrawlcontract.DocumentIngest{NormalizedURL: target, FetchedAt: at},
	}
}

func TestRequestedOnlyEvidenceDoesNotConfirmTargetPosting(t *testing.T) {
	history, _ := openCompletionHistory(t)
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	batch := redirectHistoryBatch(
		"https://example.test/source",
		"https://example.test/target",
		"redirect",
		at,
	)
	candidates, err := prepareObservationCandidates([]yagocrawlcontract.IngestBatch{batch}, nil)
	if err != nil {
		t.Fatal(err)
	}
	candidate := candidates[0]
	candidate.sourceURL = batch.RedirectSourceURL
	candidate.redirectSourceURL = ""
	candidate.requestedOnly = true
	if err := history.completeObservationEvidence(
		t.Context(),
		[]observationCandidate{candidate},
		[]*yagocrawlcontract.DocumentRevision{nil},
	); err != nil {
		t.Fatal(err)
	}
	if confirmed, err := history.ConfirmObservation(
		t.Context(),
		[32]byte(observationURLKey(batch.RedirectSourceURL)),
		at,
		batch.ObservationID,
		[32]byte{},
	); err != nil ||
		confirmed {
		t.Fatalf("requested-only target confirmation = %v, %v, want false, nil", confirmed, err)
	}
	consumer := NewIngestConsumer(nil, nil, observationURLReceiver{}, observationPostingReceiver{})
	consumer.OrderObservations(history)
	direct := historyBatch("later", at.Add(time.Minute))
	direct.SourceURL = batch.RedirectSourceURL
	settled := ""
	consumer.absorb(t.Context(), IngestDelivery{
		Batch: direct,
		Ack:   func(context.Context) error { settled = "ack"; return nil },
		Nak:   func(context.Context) error { settled = "nak"; return nil },
	})
	if settled != "ack" {
		t.Fatalf("direct observation settlement = %q, want ack", settled)
	}
	if confirmed, err := history.ConfirmObservation(
		t.Context(),
		[32]byte(observationURLKey(batch.RedirectSourceURL)),
		at,
		batch.ObservationID,
		[32]byte{},
	); err != nil ||
		!confirmed {
		t.Fatalf("later target confirmation = %v, %v, want true, nil", confirmed, err)
	}
}

func TestRequestedOnlyEvidenceDoesNotHideOlderTarget(t *testing.T) {
	history, _ := openCompletionHistory(t)
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	newer := redirectHistoryBatch(
		"https://example.test/source",
		"https://example.test/other",
		"newer",
		at,
	)
	candidates, err := prepareObservationCandidates([]yagocrawlcontract.IngestBatch{newer}, nil)
	if err != nil {
		t.Fatal(err)
	}
	candidate := candidates[0]
	candidate.sourceURL = newer.RedirectSourceURL
	candidate.redirectSourceURL = ""
	candidate.requestedOnly = true
	if err := history.completeObservationEvidence(
		t.Context(),
		[]observationCandidate{candidate},
		[]*yagocrawlcontract.DocumentRevision{nil},
	); err != nil {
		t.Fatal(err)
	}
	older := redirectHistoryBatch(
		"https://example.test/another",
		newer.RedirectSourceURL,
		"older",
		at.Add(-time.Minute),
	)
	dispositions, err := history.Begin(t.Context(), []yagocrawlcontract.IngestBatch{older})
	if err != nil || len(dispositions) != 1 || dispositions[0] != observationApply {
		t.Fatalf("older target = %v, %v, want apply", dispositions, err)
	}
	if err := history.Complete(t.Context(), []yagocrawlcontract.IngestBatch{older}); err != nil {
		t.Fatalf("older target completion = %v", err)
	}
	dispositions, err = history.Begin(t.Context(), []yagocrawlcontract.IngestBatch{older})
	if err != nil || len(dispositions) != 1 || dispositions[0] != observationDuplicate {
		t.Fatalf("target replay = %v, %v, want duplicate", dispositions, err)
	}
}

func TestRedirectHistorySeparatesRequestedAndTargetEvidence(t *testing.T) {
	history, _ := openCompletionHistory(t)
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	newer := redirectHistoryBatch(
		"https://example.test/a",
		"https://example.test/b",
		"newer",
		at.Add(2*time.Minute),
	)
	older := redirectHistoryBatch("https://example.test/b", "https://example.test/c", "older", at)
	if err := history.Complete(t.Context(), []yagocrawlcontract.IngestBatch{newer}); err != nil {
		t.Fatal(err)
	}
	dispositions, err := history.Begin(t.Context(), []yagocrawlcontract.IngestBatch{older})
	if err != nil || len(dispositions) != 1 || dispositions[0] != observationApply {
		t.Fatalf("distinct source = %v, %v, want apply", dispositions, err)
	}
	if err := history.Complete(t.Context(), []yagocrawlcontract.IngestBatch{older}); err != nil {
		t.Fatal(err)
	}
	dispositions, err = history.Begin(t.Context(), []yagocrawlcontract.IngestBatch{older})
	if err != nil || len(dispositions) != 1 || dispositions[0] != observationDuplicate {
		t.Fatalf("replay = %v, %v, want duplicate", dispositions, err)
	}
	conflict := older
	conflict.ProfileHandle = "another-profile"
	if _, err := history.Begin(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{conflict},
	); !errors.Is(
		err,
		errObservationEvidenceConflict,
	) {
		t.Fatalf("conflicting replay = %v, want evidence conflict", err)
	}
	middle := historyBatch("middle", at.Add(time.Minute))
	middle.SourceURL = older.RedirectSourceURL
	middle.Document = yagocrawlcontract.DocumentIngest{
		NormalizedURL: middle.SourceURL,
		FetchedAt:     middle.ObservedAt,
	}
	dispositions, err = history.Begin(t.Context(), []yagocrawlcontract.IngestBatch{middle})
	if err != nil || len(dispositions) != 1 || dispositions[0] != observationScheduleOnly {
		t.Fatalf("intermediate direct fetch = %v, %v, want schedule only", dispositions, err)
	}
	stale := middle
	stale.ObservationID = "stale"
	stale.ObservedAt = at.Add(-time.Minute)
	dispositions, err = history.Begin(t.Context(), []yagocrawlcontract.IngestBatch{stale})
	if err != nil || len(dispositions) != 1 || dispositions[0] != observationSuperseded {
		t.Fatalf("older requested fetch = %v, %v, want superseded", dispositions, err)
	}
}

func TestRedirectHistoryFindsConflictsWhenSourceIsSuperseded(t *testing.T) {
	history, _ := openCompletionHistory(t)
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	original := redirectHistoryBatch(
		"https://example.test/source",
		"https://example.test/target",
		"first",
		at,
	)
	if err := history.Complete(t.Context(), []yagocrawlcontract.IngestBatch{original}); err != nil {
		t.Fatal(err)
	}
	newer := redirectHistoryBatch(
		original.RedirectSourceURL,
		"https://example.test/other",
		"newer",
		at.Add(time.Minute),
	)
	if err := history.Complete(t.Context(), []yagocrawlcontract.IngestBatch{newer}); err != nil {
		t.Fatal(err)
	}
	conflict := original
	conflict.ProfileHandle = "another-profile"
	if _, err := history.Begin(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{conflict},
	); !errors.Is(
		err,
		errObservationEvidenceConflict,
	) {
		t.Fatalf("superseded source conflict = %v", err)
	}
	if dispositions, err := history.Begin(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{original},
	); err != nil || len(dispositions) != 1 ||
		dispositions[0] != observationSuperseded {
		t.Fatalf("superseded replay = %v, %v", dispositions, err)
	}
}

func TestRedirectHistoryRejectsGroupedSourceConflicts(t *testing.T) {
	history, engine := openCompletionHistory(t)
	first := redirectHistoryBatch(
		"https://example.test/source", "https://example.test/first", "same",
		time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
	)
	conflict := redirectHistoryBatch(
		first.RedirectSourceURL,
		"https://example.test/second",
		"same",
		first.ObservedAt,
	)
	if _, err := history.Begin(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{first, conflict},
	); !errors.Is(
		err,
		errObservationEvidenceConflict,
	) {
		t.Fatalf("grouped source conflict = %v", err)
	}
	if err := history.Complete(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{first, conflict},
	); !errors.Is(
		err,
		errObservationEvidenceConflict,
	) {
		t.Fatalf("grouped source completion = %v", err)
	}
	if engine.puts != 0 {
		t.Fatalf("conflicting group wrote %d records", engine.puts)
	}
	if err := history.Complete(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{first, first},
	); err != nil {
		t.Fatalf("identical group = %v", err)
	}
}

func TestRedirectHistoryRecoversPartialCompletion(t *testing.T) {
	for _, missing := range []string{"source", "target"} {
		t.Run(missing, func(t *testing.T) {
			verifyRedirectHistoryPartialCompletion(t, missing)
		})
	}
}

func verifyRedirectHistoryPartialCompletion(t *testing.T, missing string) {
	t.Helper()
	history, engine := openCompletionHistory(t)
	batch := redirectHistoryBatch(
		"https://example.test/source", "https://example.test/target", "redirect",
		time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
	)
	failure := errors.New("partial commit")
	engine.update = func(fn func(vault.EngineTxn) error) error {
		if err := fn(completionTxn{engine: engine, writable: true}); err != nil {
			return err
		}
		url := batch.SourceURL
		if missing == "source" {
			url = batch.RedirectSourceURL
		}
		delete(engine.buckets[urlObservationBucket], string(observationURLKey(url)))
		return failure
	}
	if err := history.Complete(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{batch},
	); !errors.Is(
		err,
		failure,
	) {
		t.Fatalf("partial completion = %v", err)
	}
	if _, err := history.Begin(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{batch},
	); !errors.Is(
		err,
		failure,
	) {
		t.Fatalf("faulted history = %v", err)
	}
	engine.update = nil
	storage, err := vault.New(engine)
	if err != nil {
		t.Fatal(err)
	}
	history, err = OpenURLObservationHistory(storage)
	if err != nil {
		t.Fatal(err)
	}
	want := observationApply
	if missing == "source" {
		want = observationScheduleOnly
	}
	dispositions, err := history.Begin(t.Context(), []yagocrawlcontract.IngestBatch{batch})
	if err != nil || len(dispositions) != 1 || dispositions[0] != want {
		t.Fatalf("recovery disposition = %v, %v, want %v", dispositions, err, want)
	}
	repairRedirectHistory(t, history, batch, missing)
	dispositions, err = history.Begin(t.Context(), []yagocrawlcontract.IngestBatch{batch})
	if err != nil || len(dispositions) != 1 || dispositions[0] != observationDuplicate {
		t.Fatalf("repaired replay = %v, %v, want duplicate", dispositions, err)
	}
}

func repairRedirectHistory(
	t *testing.T,
	history *URLObservationHistory,
	batch yagocrawlcontract.IngestBatch,
	missing string,
) {
	t.Helper()
	if missing != "source" {
		if err := history.Complete(
			t.Context(),
			[]yagocrawlcontract.IngestBatch{batch},
		); err != nil {
			t.Fatalf("repair target evidence = %v", err)
		}
		return
	}
	candidates, err := prepareObservationCandidates([]yagocrawlcontract.IngestBatch{batch}, nil)
	if err != nil {
		t.Fatal(err)
	}
	candidates[0].sourceURL = batch.RedirectSourceURL
	candidates[0].redirectSourceURL = ""
	candidates[0].requestedOnly = true
	if err := history.completeObservationEvidence(
		t.Context(), candidates, []*yagocrawlcontract.DocumentRevision{nil},
	); err != nil {
		t.Fatalf("repair source evidence = %v", err)
	}
}

type redirectFetch struct {
	url     string
	profile string
	fetched time.Time
}

type redirectFetchRecorder struct {
	fetches []redirectFetch
}

func (r *redirectFetchRecorder) RecordFetch(
	_ context.Context,
	url, profile string,
	fetched time.Time,
) error {
	r.fetches = append(r.fetches, redirectFetch{url: url, profile: profile, fetched: fetched})
	return nil
}

type redirectObservationRun struct {
	history  *URLObservationHistory
	recorder *redirectFetchRecorder
	metadata *countingMetadataReceiver
	consumer *IngestConsumer
	acks     int
	naks     int
}

func newRedirectObservationRun(t *testing.T) *redirectObservationRun {
	t.Helper()
	storage, err := memvault.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	history, err := OpenURLObservationHistory(storage)
	if err != nil {
		t.Fatal(err)
	}
	recorder := &redirectFetchRecorder{}
	metadata := &countingMetadataReceiver{}
	consumer := NewIngestConsumer(nil, nil, metadata, observationPostingReceiver{})
	consumer.OrderObservations(history)
	consumer.RecordFetches(recorder)
	return &redirectObservationRun{
		history: history, recorder: recorder, metadata: metadata, consumer: consumer,
	}
}

func (r *redirectObservationRun) absorb(t *testing.T, batch yagocrawlcontract.IngestBatch) {
	t.Helper()
	batch.ProfileHandle = "profile"
	r.consumer.absorb(t.Context(), IngestDelivery{
		Batch: batch,
		Ack:   func(context.Context) error { r.acks++; return nil },
		Nak:   func(context.Context) error { r.naks++; return nil },
	})
}

func TestRedirectScheduleOnlyKeepsNewerTargetEvidence(t *testing.T) {
	for _, newerTarget := range []bool{false, true} {
		name := "full target absorption"
		if newerTarget {
			name = "source schedule only"
		}
		t.Run(name, func(t *testing.T) {
			verifyRedirectScheduleDecision(t, newerTarget)
		})
	}
}

func verifyRedirectScheduleDecision(t *testing.T, newerTarget bool) {
	t.Helper()
	run := newRedirectObservationRun(t)
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	batch := redirectHistoryBatch(
		"https://example.test/source",
		"https://example.test/target",
		"redirect",
		at,
	)
	batch.ProfileHandle = "profile"
	if newerTarget {
		newer := historyBatch("newer", at.Add(time.Minute))
		newer.SourceURL = batch.SourceURL
		newer.Document = yagocrawlcontract.DocumentIngest{
			NormalizedURL: batch.SourceURL, FetchedAt: newer.ObservedAt,
		}
		run.absorb(t, newer)
	}
	before, _, err := run.history.readObservation(t.Context(), batch.SourceURL)
	if err != nil {
		t.Fatal(err)
	}
	run.absorb(t, batch)
	after, found, err := run.history.readObservation(t.Context(), batch.SourceURL)
	if err != nil || !found {
		t.Fatalf("target history present = %v, error = %v", found, err)
	}
	if newerTarget && !reflect.DeepEqual(before, after) {
		t.Fatalf("target history changed from %+v to %+v", before, after)
	}
	if !newerTarget && after.ObservationID != batch.ObservationID {
		t.Fatalf("target observation = %q, want %q", after.ObservationID, batch.ObservationID)
	}
	if run.acks != 1+map[bool]int{false: 0, true: 1}[newerTarget] || run.naks != 0 ||
		run.metadata.calls != 1 {
		t.Fatalf(
			"settlements = %d ack, %d nak; metadata calls = %d",
			run.acks,
			run.naks,
			run.metadata.calls,
		)
	}
	assertRequestedEvidence(t, run.history, batch)
	want := []redirectFetch{}
	if newerTarget {
		want = append(
			want,
			redirectFetch{url: batch.SourceURL, profile: "profile", fetched: at.Add(time.Minute)},
		)
	}
	want = append(
		want,
		redirectFetch{url: batch.RedirectSourceURL, profile: "profile", fetched: at},
	)
	if !reflect.DeepEqual(run.recorder.fetches, want) {
		t.Fatalf("fetches = %+v, want %+v", run.recorder.fetches, want)
	}
}

func TestDirectScheduleOnlyKeepsNewerTargetEvidence(t *testing.T) {
	run := newRedirectObservationRun(t)
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	older := redirectHistoryBatch(
		"https://example.test/source",
		"https://example.test/other",
		"older",
		at,
	)
	newer := redirectHistoryBatch(
		"https://example.test/another",
		older.RedirectSourceURL,
		"newer",
		at.Add(2*time.Minute),
	)
	run.absorb(t, older)
	run.absorb(t, newer)
	before, found, err := run.history.readObservation(t.Context(), older.RedirectSourceURL)
	if err != nil || !found {
		t.Fatalf("target history present = %v, error = %v", found, err)
	}
	direct := historyBatch("middle", at.Add(time.Minute))
	direct.SourceURL = older.RedirectSourceURL
	direct.Document = yagocrawlcontract.DocumentIngest{
		NormalizedURL: direct.SourceURL,
		FetchedAt:     direct.ObservedAt,
	}
	run.absorb(t, direct)
	after, found, err := run.history.readObservation(t.Context(), direct.SourceURL)
	if err != nil || !found {
		t.Fatalf("target history present = %v, error = %v", found, err)
	}
	requested, present := requestedObservation(after, found)
	after.Requested = before.Requested
	if !present || requested.ObservationID != direct.ObservationID ||
		!reflect.DeepEqual(before, after) {
		t.Fatalf("direct requested evidence = %+v, target history = %+v", requested, after)
	}
	if run.acks != 3 || run.naks != 0 || run.metadata.calls != 2 {
		t.Fatalf(
			"settlements = %d ack, %d nak; metadata calls = %d",
			run.acks,
			run.naks,
			run.metadata.calls,
		)
	}
	want := []redirectFetch{
		{url: older.RedirectSourceURL, profile: "profile", fetched: at},
		{url: newer.RedirectSourceURL, profile: "profile", fetched: newer.ObservedAt},
		{url: direct.SourceURL, profile: "profile", fetched: direct.ObservedAt},
	}
	if !reflect.DeepEqual(run.recorder.fetches, want) {
		t.Fatalf("fetches = %+v, want %+v", run.recorder.fetches, want)
	}
}

func assertRequestedEvidence(
	t *testing.T,
	history *URLObservationHistory,
	batch yagocrawlcontract.IngestBatch,
) {
	t.Helper()
	record, found, err := history.readObservation(t.Context(), batch.RedirectSourceURL)
	requested, present := requestedObservation(record, found)
	if err != nil || !present || requested.ObservationID != batch.ObservationID {
		t.Fatalf("requested observation = %+v, present = %v, error = %v", requested, present, err)
	}
}

func TestScheduleOnlyCompletionFailureRedelivers(t *testing.T) {
	history, engine := openCompletionHistory(t)
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	batch := redirectHistoryBatch(
		"https://example.test/source",
		"https://example.test/target",
		"redirect",
		at,
	)
	newer := historyBatch("newer", at.Add(time.Minute))
	newer.SourceURL = batch.SourceURL
	if err := history.Complete(t.Context(), []yagocrawlcontract.IngestBatch{newer}); err != nil {
		t.Fatal(err)
	}
	consumer := NewIngestConsumer(nil, nil, observationURLReceiver{}, observationPostingReceiver{})
	consumer.OrderObservations(history)
	acks, naks := 0, 0
	delivery := IngestDelivery{
		Batch: batch,
		Ack:   func(context.Context) error { acks++; return nil },
		Nak:   func(context.Context) error { naks++; return nil },
	}
	failure := errors.New("completion failed")
	engine.update = func(func(vault.EngineTxn) error) error { return failure }
	consumer.absorb(t.Context(), delivery)
	if acks != 0 || naks != 1 {
		t.Fatalf("failed completion: %d ack, %d nak", acks, naks)
	}
	engine.update = nil
	consumer.absorb(t.Context(), delivery)
	if acks != 1 || naks != 1 {
		t.Fatalf("successful retry: %d ack, %d nak", acks, naks)
	}
	assertRequestedEvidence(t, history, batch)
}

func TestRedirectTargetReadFailureStopsObservationOrdering(t *testing.T) {
	history, engine := openCompletionHistory(t)
	batch := redirectHistoryBatch(
		"https://example.test/source", "https://example.test/target", "redirect",
		time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
	)
	failure := errors.New("target read failed")
	views := 0
	engine.view = func(fn func(vault.EngineTxn) error) error {
		views++
		if views == 2 {
			return failure
		}
		return fn(completionTxn{engine: engine})
	}
	if _, err := history.Begin(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{batch},
	); !errors.Is(
		err,
		failure,
	) {
		t.Fatalf("target read error = %v, want %v", err, failure)
	}
	engine.view = nil
	dispositions, err := history.Begin(t.Context(), []yagocrawlcontract.IngestBatch{batch})
	if err != nil || len(dispositions) != 1 || dispositions[0] != observationApply {
		t.Fatalf("readable history = %v, %v, want apply", dispositions, err)
	}
}

func TestRequestedCompletionRejectsConflictAndSupersession(t *testing.T) {
	for _, conflict := range []bool{false, true} {
		name := "superseded"
		if conflict {
			name = "conflicting identity"
		}
		t.Run(name, func(t *testing.T) { verifyRequestedCompletionRefusal(t, conflict) })
	}
}

func verifyRequestedCompletionRefusal(t *testing.T, conflict bool) {
	t.Helper()
	history, engine := openCompletionHistory(t)
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	current := redirectHistoryBatch(
		"https://example.test/source",
		"https://example.test/target",
		"current",
		at,
	)
	if err := history.Complete(t.Context(), []yagocrawlcontract.IngestBatch{current}); err != nil {
		t.Fatal(err)
	}
	candidate := current
	candidate.SourceURL = "https://example.test/other"
	candidate.Document.NormalizedURL = candidate.SourceURL
	if !conflict {
		candidate.ObservationID = "older"
		candidate.ObservedAt = at.Add(-time.Minute)
		candidate.Document.FetchedAt = candidate.ObservedAt
	}
	puts := engine.puts
	err := history.Complete(t.Context(), []yagocrawlcontract.IngestBatch{candidate})
	if conflict && !errors.Is(err, errObservationEvidenceConflict) {
		t.Fatalf("conflicting completion = %v", err)
	}
	if !conflict && (err == nil || !strings.Contains(err.Error(), "no longer current")) {
		t.Fatalf("superseded completion = %v", err)
	}
	if engine.puts != puts {
		t.Fatalf("refused completion wrote %d records", engine.puts-puts)
	}
	if err := history.Complete(t.Context(), []yagocrawlcontract.IngestBatch{current}); err != nil {
		t.Fatalf("unchanged completion = %v", err)
	}
	if engine.puts != puts {
		t.Fatalf("unchanged completion wrote %d records", engine.puts-puts)
	}
	assertRequestedEvidence(t, history, current)
}

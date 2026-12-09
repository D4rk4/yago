package crawlresults

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type completionEngine struct {
	*observationFaultEngine
	update     func(func(vault.EngineTxn) error) error
	view       func(func(vault.EngineTxn) error) error
	afterRead  func()
	afterWrite func()
	puts       int
}

func (e *completionEngine) Update(_ context.Context, fn func(vault.EngineTxn) error) error {
	if e.update != nil {
		return e.update(fn)
	}
	return fn(completionTxn{engine: e, writable: true})
}

func (e *completionEngine) View(_ context.Context, fn func(vault.EngineTxn) error) error {
	if e.view != nil {
		return e.view(fn)
	}
	return fn(completionTxn{engine: e})
}

type completionTxn struct {
	engine   *completionEngine
	writable bool
}

func (t completionTxn) Bucket(name vault.Name) vault.EngineBucket {
	return completionBucket{
		observationFaultBucket: observationFaultBucket{
			engine: t.engine.observationFaultEngine,
			name:   name,
		},
		engine: t.engine,
	}
}

func (t completionTxn) Writable() bool { return t.writable }

type completionBucket struct {
	observationFaultBucket
	engine *completionEngine
}

func (b completionBucket) Get(key vault.Key) []byte {
	value := b.observationFaultBucket.Get(key)
	if b.name == urlObservationBucket && b.engine.afterRead != nil {
		b.engine.afterRead()
	}
	return value
}

func (b completionBucket) Put(key vault.Key, value []byte) error {
	if b.name == urlObservationBucket {
		b.engine.puts++
	}
	err := b.observationFaultBucket.Put(key, value)
	if b.name == urlObservationBucket && b.engine.afterWrite != nil {
		b.engine.afterWrite()
	}
	return err
}

func openCompletionHistory(t *testing.T) (*URLObservationHistory, *completionEngine) {
	t.Helper()
	engine := &completionEngine{observationFaultEngine: newObservationFaultEngine()}
	storage, err := vault.New(engine)
	if err != nil {
		t.Fatal(err)
	}
	history, err := OpenURLObservationHistory(storage)
	if err != nil {
		t.Fatal(err)
	}
	return history, engine
}

func TestObservationCompletionPrevalidatesGroup(t *testing.T) {
	base := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	first := historyBatch("first", base)
	first.SourceURL = "https://example.org/first"
	current := historyBatch("current", base.Add(time.Hour))
	current.SourceURL = "https://example.org/current"
	older := historyBatch("older", base)
	older.SourceURL = current.SourceURL
	tests := []struct {
		name      string
		batches   []yagocrawlcontract.IngestBatch
		revisions []*yagocrawlcontract.DocumentRevision
	}{
		{
			"later superseded",
			[]yagocrawlcontract.IngestBatch{first, older},
			[]*yagocrawlcontract.DocumentRevision{nil, nil},
		},
		{
			"short revisions",
			[]yagocrawlcontract.IngestBatch{first, current},
			[]*yagocrawlcontract.DocumentRevision{nil},
		},
		{
			"long revisions",
			[]yagocrawlcontract.IngestBatch{first},
			[]*yagocrawlcontract.DocumentRevision{nil, nil},
		},
		{
			"invalid revision time",
			[]yagocrawlcontract.IngestBatch{first, current},
			[]*yagocrawlcontract.DocumentRevision{
				nil,
				{FetchedAt: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)},
			},
		},
		{
			"invalid revision UTF-8",
			[]yagocrawlcontract.IngestBatch{first, current},
			[]*yagocrawlcontract.DocumentRevision{nil, {ContentHash: string([]byte{0xff})}},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			history, engine := openCompletionHistory(t)
			if err := history.Complete(
				t.Context(),
				[]yagocrawlcontract.IngestBatch{current},
			); err != nil {
				t.Fatal(err)
			}
			engine.puts = 0
			if err := history.CompleteAbsorbed(
				t.Context(),
				test.batches,
				test.revisions,
			); err == nil {
				t.Fatal("invalid group was accepted")
			}
			if engine.puts != 0 {
				t.Fatalf("invalid group attempted %d observation writes", engine.puts)
			}
			if err := history.Complete(
				t.Context(),
				[]yagocrawlcontract.IngestBatch{first},
			); err != nil {
				t.Fatalf("history became unusable after validation: %v", err)
			}
		})
	}
}

func TestEvidenceCompletionPrevalidatesRevisions(t *testing.T) {
	first := historyBatch("first", time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
	first.SourceURL = "https://example.org/first"
	second := historyBatch("second", first.ObservedAt)
	second.SourceURL = "https://example.org/second"
	batches := []yagocrawlcontract.IngestBatch{first, second}
	tests := []struct {
		name      string
		revisions []*yagocrawlcontract.DocumentRevision
	}{
		{name: "short", revisions: []*yagocrawlcontract.DocumentRevision{nil}},
		{name: "long", revisions: []*yagocrawlcontract.DocumentRevision{nil, nil, nil}},
		{name: "invalid UTF-8", revisions: []*yagocrawlcontract.DocumentRevision{
			nil, {ContentHash: string([]byte{0xff})},
		}},
		{name: "invalid time", revisions: []*yagocrawlcontract.DocumentRevision{
			nil, {FetchedAt: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)},
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			history, engine := openCompletionHistory(t)
			evidence, err := prepareObservationCandidates(batches, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := history.completeObservationEvidence(
				t.Context(),
				evidence,
				test.revisions,
			); err == nil {
				t.Fatal("invalid revisions were accepted")
			}
			if engine.puts != 0 {
				t.Fatalf("invalid revisions attempted %d writes", engine.puts)
			}
			if err := history.completeObservationEvidence(t.Context(), evidence,
				[]*yagocrawlcontract.DocumentRevision{nil, nil}); err != nil {
				t.Fatalf("valid retry = %v", err)
			}
			if engine.puts != 2 {
				t.Fatalf("valid retry wrote %d records, want two", engine.puts)
			}
		})
	}
}

func TestEvidenceCompletionCopiesRevisionAndPreservesOriginalCandidate(t *testing.T) {
	history, _ := openCompletionHistory(t)
	batch := historyBatch("legacy", time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
	evidence, err := prepareObservationCandidates([]yagocrawlcontract.IngestBatch{batch}, nil)
	if err != nil {
		t.Fatal(err)
	}
	original := evidence[0]
	revision := &yagocrawlcontract.DocumentRevision{ContentHash: "legacy"}
	if err := history.completeObservationEvidence(t.Context(), evidence,
		[]*yagocrawlcontract.DocumentRevision{revision}); err != nil {
		t.Fatalf("legacy evidence completion = %v", err)
	}
	if evidence[0] != original || evidence[0].record.AbsorbedRevision != nil ||
		revision.ContentHash != "legacy" {
		t.Fatal("completion changed its candidate or revision input")
	}
	revision.ContentHash = "changed"
	revisions, err := history.AbsorbedRevisions(t.Context(), []yagocrawlcontract.IngestBatch{batch})
	if err != nil || len(revisions) != 1 || revisions[0] == nil ||
		revisions[0].ContentHash != "legacy" {
		t.Fatalf("stored revision = %v, %v", revisions, err)
	}
	dispositions, err := history.Begin(t.Context(), []yagocrawlcontract.IngestBatch{batch})
	if err != nil || len(dispositions) != 1 || dispositions[0] != observationDuplicate {
		t.Fatalf("original retry = %v, %v", dispositions, err)
	}
}

func TestEvidenceCompletionCancellationPreservesFaultSemantics(t *testing.T) {
	for _, test := range []struct {
		name       string
		afterWrite bool
	}{{name: "before write"}, {name: "after write", afterWrite: true}} {
		t.Run(test.name, func(t *testing.T) {
			verifyEvidenceCancellation(t, test.afterWrite)
		})
	}
}

func verifyEvidenceCancellation(t *testing.T, afterWrite bool) {
	t.Helper()
	history, engine := openCompletionHistory(t)
	first := historyBatch("first", time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
	first.SourceURL = "https://example.org/first"
	second := historyBatch("second", first.ObservedAt)
	second.SourceURL = "https://example.org/second"
	batches := []yagocrawlcontract.IngestBatch{first, second}
	evidence, err := prepareObservationCandidates(batches, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if afterWrite {
		engine.afterWrite = cancel
	} else {
		reads := 0
		engine.afterRead = func() {
			reads++
			if reads == len(batches) {
				cancel()
			}
		}
	}
	revisions := []*yagocrawlcontract.DocumentRevision{nil, nil}
	if err := history.completeObservationEvidence(
		ctx,
		evidence,
		revisions,
	); !errors.Is(
		err,
		context.Canceled,
	) {
		t.Fatalf("completion = %v, want cancellation", err)
	}
	if afterWrite {
		if engine.puts != 1 {
			t.Fatalf("writes after cancellation = %d, want one", engine.puts)
		}
		if err := history.completeObservationEvidence(
			t.Context(),
			evidence,
			nil,
		); !errors.Is(
			err,
			context.Canceled,
		) {
			t.Fatalf("invalid retry bypassed fault: %v", err)
		}
		requireObservationFault(t, history, first, context.Canceled)
		return
	}
	if engine.puts != 0 {
		t.Fatalf("writes before cancellation = %d, want none", engine.puts)
	}
	engine.afterRead = nil
	if err := history.completeObservationEvidence(t.Context(), evidence, revisions); err != nil {
		t.Fatalf("retry after pre-write cancellation = %v", err)
	}
}

func TestObservationCompletionPreservesLegacyRevisionHint(t *testing.T) {
	history, _ := openCompletionHistory(t)
	batch := historyBatch("legacy", time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
	revision := &yagocrawlcontract.DocumentRevision{ContentHash: "legacy"}
	if err := history.CompleteAbsorbed(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{batch},
		[]*yagocrawlcontract.DocumentRevision{revision},
	); err != nil {
		t.Fatalf("legacy revision completion = %v", err)
	}
	revisions, err := history.AbsorbedRevisions(t.Context(), []yagocrawlcontract.IngestBatch{batch})
	if err != nil || len(revisions) != 1 || revisions[0] == nil ||
		!revisions[0].Matches(*revision) {
		t.Fatalf("legacy revision = %v, %v", revisions, err)
	}
}

func TestObservationCompletionRejectsGroupConflictsBeforeWrites(t *testing.T) {
	base := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	first := historyBatch("same", base)
	changed := first
	changed.ProfileHandle = "changed"
	newer := historyBatch("newer", base.Add(time.Second))
	tests := []struct {
		name    string
		batches []yagocrawlcontract.IngestBatch
	}{
		{"equal", []yagocrawlcontract.IngestBatch{first, changed}},
		{"nonwinning", []yagocrawlcontract.IngestBatch{first, newer, changed}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			history, engine := openCompletionHistory(t)
			if _, err := history.Begin(t.Context(), test.batches); err == nil {
				t.Error("conflicting group was accepted by begin")
			}
			if err := history.Complete(t.Context(), test.batches); err == nil {
				t.Fatal("conflicting group was completed")
			}
			if engine.puts != 0 {
				t.Fatalf("conflicting group attempted %d writes", engine.puts)
			}
			if err := history.Complete(
				t.Context(),
				[]yagocrawlcontract.IngestBatch{first},
			); err != nil {
				t.Fatalf("valid observation after conflict: %v", err)
			}
		})
	}
}

func TestObservationHistoryEmptyOperations(t *testing.T) {
	history, _ := openCompletionHistory(t)
	dispositions, err := history.Begin(t.Context(), nil)
	if err != nil || len(dispositions) != 0 {
		t.Fatalf("empty begin = %v, %v", dispositions, err)
	}
	revisions, err := history.AbsorbedRevisions(t.Context(), nil)
	if err != nil || len(revisions) != 0 {
		t.Fatalf("empty revisions = %v, %v", revisions, err)
	}
	if err := history.Complete(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if err := history.CompleteAbsorbed(t.Context(), nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestObservationCompletionPreservesGroupOrdering(t *testing.T) {
	base := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	older := historyBatch("older", base)
	newer := historyBatch("newer", base.Add(time.Second))
	t.Run("ascending", func(t *testing.T) {
		history, _ := openCompletionHistory(t)
		if err := history.Complete(
			t.Context(),
			[]yagocrawlcontract.IngestBatch{older, newer, newer},
		); err != nil {
			t.Fatal(err)
		}
		dispositions, err := history.Begin(
			t.Context(),
			[]yagocrawlcontract.IngestBatch{older, newer},
		)
		if err != nil || len(dispositions) != 2 || dispositions[0] != observationSuperseded ||
			dispositions[1] != observationDuplicate {
			t.Fatalf("completed group = %v, %v", dispositions, err)
		}
	})
	t.Run("descending", func(t *testing.T) {
		history, engine := openCompletionHistory(t)
		if err := history.Complete(
			t.Context(),
			[]yagocrawlcontract.IngestBatch{newer, older},
		); err == nil {
			t.Fatal("descending group was accepted")
		}
		if engine.puts != 0 {
			t.Fatalf("descending group attempted %d writes", engine.puts)
		}
	})
	t.Run("equal instant with another zone", func(t *testing.T) {
		history, engine := openCompletionHistory(t)
		changed := older
		changed.ObservedAt = older.ObservedAt.In(time.FixedZone("other", 60*60))
		changed.ProfileHandle = "changed"
		if err := history.Complete(
			t.Context(),
			[]yagocrawlcontract.IngestBatch{older, newer, changed},
		); err == nil {
			t.Fatal("conflicting equal instant was accepted")
		}
		if engine.puts != 0 {
			t.Fatalf("conflicting equal instant attempted %d writes", engine.puts)
		}
	})
}

func TestObservationCompletionCancellationBeforeFirstWrite(t *testing.T) {
	history, engine := openCompletionHistory(t)
	first := historyBatch("first", time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
	first.SourceURL = "https://example.org/first"
	second := historyBatch("second", first.ObservedAt)
	second.SourceURL = "https://example.org/second"
	batches := []yagocrawlcontract.IngestBatch{first, second}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reads := 0
	engine.afterRead = func() {
		reads++
		if reads == len(batches) {
			cancel()
		}
	}
	if err := history.Complete(ctx, batches); !errors.Is(err, context.Canceled) {
		t.Fatalf("completion = %v, want cancellation", err)
	}
	if engine.puts != 0 || len(engine.buckets[urlObservationBucket]) != 0 {
		t.Fatalf("canceled completion wrote %d records", engine.puts)
	}
	engine.afterRead = nil
	if err := history.Complete(t.Context(), batches); err != nil {
		t.Fatalf("retry after pre-write cancellation = %v", err)
	}
	if engine.puts != 2 {
		t.Fatalf("retry wrote %d records, want two", engine.puts)
	}
	dispositions, err := history.Begin(t.Context(), batches)
	if err != nil || len(dispositions) != 2 || dispositions[0] != observationDuplicate ||
		dispositions[1] != observationDuplicate {
		t.Fatalf("retry dispositions = %v, %v", dispositions, err)
	}
}

func TestObservationCompletionCancellationAfterFirstWrite(t *testing.T) {
	history, engine := openCompletionHistory(t)
	first := historyBatch("first", time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
	first.SourceURL = "https://example.org/first"
	second := historyBatch("second", first.ObservedAt)
	second.SourceURL = "https://example.org/second"
	batches := []yagocrawlcontract.IngestBatch{first, second}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	engine.afterWrite = cancel
	if err := history.Complete(ctx, batches); !errors.Is(err, context.Canceled) {
		t.Fatalf("completion = %v, want cancellation", err)
	}
	if engine.puts != 1 ||
		engine.buckets[urlObservationBucket][string(observationURLKey(first.SourceURL))] == nil ||
		engine.buckets[urlObservationBucket][string(observationURLKey(second.SourceURL))] != nil {
		t.Fatalf("canceled completion attempted %d writes, want only the first", engine.puts)
	}
	requireObservationFault(t, history, first, context.Canceled)
}

func TestObservationCompletionNormalGroupAndNoOp(t *testing.T) {
	history, engine := openCompletionHistory(t)
	first := historyBatch("first", time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
	first.SourceURL = "https://example.org/first"
	second := historyBatch("second", first.ObservedAt)
	second.SourceURL = "https://example.org/second"
	batches := []yagocrawlcontract.IngestBatch{first, second}
	if err := history.Complete(t.Context(), batches); err != nil {
		t.Fatal(err)
	}
	if engine.puts != 2 {
		t.Fatalf("normal completion wrote %d records, want two", engine.puts)
	}
	if err := history.Complete(t.Context(), batches); err != nil {
		t.Fatalf("equal completion = %v", err)
	}
	if engine.puts != 2 {
		t.Fatalf("equal completion attempted %d additional writes", engine.puts-2)
	}
	dispositions, err := history.Begin(t.Context(), batches)
	if err != nil || len(dispositions) != 2 || dispositions[0] != observationDuplicate ||
		dispositions[1] != observationDuplicate {
		t.Fatalf("completed dispositions = %v, %v", dispositions, err)
	}
}

func TestObservationCompletionWaitsForVisibleFailure(t *testing.T) {
	history, engine := openCompletionHistory(t)
	batch := historyBatch("current", time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
	visible := make(chan struct{})
	release := make(chan struct{})
	failure := errors.New("commit failed")
	engine.update = func(fn func(vault.EngineTxn) error) error {
		if err := fn(completionTxn{engine: engine, writable: true}); err != nil {
			return err
		}
		close(visible)
		<-release
		return failure
	}
	completed := make(chan error, 1)
	go func() { completed <- history.Complete(context.Background(), []yagocrawlcontract.IngestBatch{batch}) }()
	<-visible
	started := make(chan string, 2)
	read := make(chan error, 2)
	go func() {
		started <- "begin"
		_, err := history.Begin(context.Background(), []yagocrawlcontract.IngestBatch{batch})
		read <- err
	}()
	go func() {
		started <- "revision"
		_, err := history.AbsorbedRevisions(
			context.Background(),
			[]yagocrawlcontract.IngestBatch{batch},
		)
		read <- err
	}()
	<-started
	<-started
	select {
	case err := <-read:
		close(release)
		<-completed
		t.Fatalf("reader returned before completion outcome: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if err := <-completed; !errors.Is(err, failure) {
		t.Fatalf("completion = %v, want commit failure", err)
	}
	for range 2 {
		if err := <-read; !errors.Is(err, failure) {
			t.Errorf("reader accepted visible but uncertain completion: %v", err)
		}
	}
	requireObservationFault(t, history, batch, failure)
}

func requireObservationFault(
	t *testing.T,
	history *URLObservationHistory,
	batch yagocrawlcontract.IngestBatch,
	failure error,
) {
	t.Helper()
	for range 2 {
		if _, err := history.Begin(
			t.Context(),
			[]yagocrawlcontract.IngestBatch{batch},
		); !errors.Is(err, failure) {
			t.Errorf("fault was not retained: %v", err)
		}
		if _, err := history.AbsorbedRevisions(
			t.Context(),
			[]yagocrawlcontract.IngestBatch{batch},
		); !errors.Is(err, failure) {
			t.Errorf("revision read ignored retained fault: %v", err)
		}
	}
	if err := history.Complete(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{batch},
	); !errors.Is(
		err,
		failure,
	) {
		t.Errorf("completion ignored retained fault: %v", err)
	}
	if err := history.Complete(t.Context(), nil); !errors.Is(err, failure) {
		t.Errorf("empty completion ignored retained fault: %v", err)
	}
	if _, err := history.Begin(t.Context(), nil); !errors.Is(err, failure) {
		t.Errorf("empty begin ignored retained fault: %v", err)
	}
	if _, err := history.AbsorbedRevisions(t.Context(), nil); !errors.Is(err, failure) {
		t.Errorf("empty revision read ignored retained fault: %v", err)
	}
	invalid := batch
	invalid.ObservationID = string([]byte{0xff})
	if _, err := history.Begin(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{invalid},
	); !errors.Is(
		err,
		failure,
	) {
		t.Errorf("invalid begin bypassed fault: %v", err)
	}
	if err := history.CompleteAbsorbed(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{invalid},
		nil,
	); !errors.Is(
		err,
		failure,
	) {
		t.Errorf("invalid completion bypassed fault: %v", err)
	}
}

func TestObservationCompletionFaultsOnGroupedPartialWrite(t *testing.T) {
	history, engine := openCompletionHistory(t)
	first := historyBatch("first", time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
	second := first
	second.SourceURL = "https://example.org/second"
	failure := errors.New("partial commit")
	engine.update = func(fn func(vault.EngineTxn) error) error {
		if err := fn(completionTxn{engine: engine, writable: true}); err != nil {
			return err
		}
		delete(engine.buckets[urlObservationBucket], string(observationURLKey(second.SourceURL)))
		return failure
	}
	if err := history.Complete(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{first, second},
	); !errors.Is(
		err,
		failure,
	) {
		t.Fatalf("completion = %v", err)
	}
	if len(engine.buckets[urlObservationBucket]) != 1 {
		t.Fatalf("visible records = %d, want one", len(engine.buckets[urlObservationBucket]))
	}
	if _, err := history.Begin(t.Context(), []yagocrawlcontract.IngestBatch{second}); err == nil {
		t.Fatal("partial write did not fault whole history")
	}
}

func TestObservationCompletionRetainsAttemptAcrossCallbackReplay(t *testing.T) {
	history, engine := openCompletionHistory(t)
	batch := historyBatch("same", time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
	failure := errors.New("replayed commit failed")
	engine.update = func(fn func(vault.EngineTxn) error) error {
		if err := fn(completionTxn{engine: engine, writable: true}); err != nil {
			return err
		}
		if err := fn(completionTxn{engine: engine, writable: true}); err != nil {
			return err
		}
		return failure
	}
	if err := history.Complete(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{batch},
	); !errors.Is(
		err,
		failure,
	) {
		t.Fatalf("replayed completion = %v", err)
	}
	if engine.puts == 0 {
		t.Fatal("first callback did not attempt a write")
	}
	if _, err := history.Begin(t.Context(), []yagocrawlcontract.IngestBatch{batch}); err == nil {
		t.Fatal("callback replay cleared the fault")
	}
}

func TestObservationCompletionNoMutationFailureLeavesHistoryUsable(t *testing.T) {
	history, engine := openCompletionHistory(t)
	batch := historyBatch("same", time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
	if err := history.Complete(t.Context(), []yagocrawlcontract.IngestBatch{batch}); err != nil {
		t.Fatal(err)
	}
	engine.puts = 0
	failure := errors.New("no-op failed")
	engine.update = func(fn func(vault.EngineTxn) error) error {
		if err := fn(completionTxn{engine: engine, writable: true}); err != nil {
			return err
		}
		return failure
	}
	if err := history.Complete(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{batch},
	); !errors.Is(
		err,
		failure,
	) {
		t.Fatalf("no-op completion = %v", err)
	}
	if engine.puts != 0 {
		t.Fatalf("equal completion attempted %d writes", engine.puts)
	}
	dispositions, err := history.Begin(t.Context(), []yagocrawlcontract.IngestBatch{batch})
	if err != nil || len(dispositions) != 1 || dispositions[0] != observationDuplicate {
		t.Fatalf("read after no-op failure = %v, %v", dispositions, err)
	}
	engine.update = nil
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	newer := batch
	newer.ObservedAt = newer.ObservedAt.Add(time.Second)
	if err := history.Complete(
		ctx,
		[]yagocrawlcontract.IngestBatch{newer},
	); !errors.Is(
		err,
		context.Canceled,
	) {
		t.Fatalf("canceled completion = %v", err)
	}
	if err := history.Complete(t.Context(), []yagocrawlcontract.IngestBatch{newer}); err != nil {
		t.Fatalf("history refused completion after cancellation: %v", err)
	}
}

func TestObservationReadsUseOneKeyPerView(t *testing.T) {
	history, engine := openCompletionHistory(t)
	first := historyBatch("first", time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
	second := first
	second.SourceURL = "https://example.org/second"
	if err := history.Complete(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{first, second},
	); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var views int
	engine.view = func(fn func(vault.EngineTxn) error) error {
		mu.Lock()
		defer mu.Unlock()
		views++
		return fn(
			singleKeyObservationTxn{completionTxn: completionTxn{engine: engine}, key: new(string)},
		)
	}
	if _, err := history.Begin(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{first, second},
	); err != nil {
		t.Fatal(err)
	}
	if _, err := history.AbsorbedRevisions(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{first, second},
	); err != nil {
		t.Fatal(err)
	}
	if views != 4 {
		t.Fatalf("views = %d, want four", views)
	}
}

type singleKeyObservationTxn struct {
	completionTxn
	key *string
}

func (t singleKeyObservationTxn) Bucket(name vault.Name) vault.EngineBucket {
	return &singleKeyObservationBucket{
		completionBucket: completionBucket{
			observationFaultBucket: observationFaultBucket{
				engine: t.engine.observationFaultEngine,
				name:   name,
			},
			engine: t.engine,
		},
		key: t.key,
	}
}

type singleKeyObservationBucket struct {
	completionBucket
	key *string
}

func (b *singleKeyObservationBucket) Get(key vault.Key) []byte {
	if *b.key != "" && *b.key != string(key) {
		panic(fmt.Sprintf("multiple keys in one view: %x and %x", *b.key, key))
	}
	*b.key = string(key)
	return b.completionBucket.Get(key)
}

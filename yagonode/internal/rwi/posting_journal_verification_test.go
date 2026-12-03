package rwi

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestPostingJournalOpenDefaultAndLimitRefusals(t *testing.T) {
	engine := &journalTestEngine{scriptedEngine: newScriptedEngine()}
	storage, err := vault.New(engine)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := OpenPostingJournal(t.Context(), storage)
	if err != nil {
		t.Fatalf("open default journal: %v", err)
	}
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	appendJournalTest(t, journal, revision, true)
	if found, err := journal.Lookup(
		t.Context(),
		revision.Identity,
		revision.Fingerprint,
	); !found ||
		err != nil {
		t.Fatalf("default journal lookup = %t, %v", found, err)
	}
	for _, invalid := range []struct {
		name   string
		change func(*postingJournalLimits)
	}{
		{"revisions", func(l *postingJournalLimits) { l.revisions = 0 }},
		{"bytes", func(l *postingJournalLimits) { l.bytes = 0 }},
		{"record bytes", func(l *postingJournalLimits) { l.recordBytes = postingJournalStaleReserve - 1 }},
		{"identity bytes", func(l *postingJournalLimits) { l.identityBytes = 0 }},
		{"page size", func(l *postingJournalLimits) { l.pageSize = 0 }},
	} {
		t.Run(invalid.name, func(t *testing.T) {
			limits := journalLimitsForTest()
			invalid.change(&limits)
			got, err := openPostingJournal(t.Context(), storage, limits)
			if got != nil || !errors.Is(err, ErrPostingJournalMalformed) {
				t.Fatalf("invalid limits = %v, %v", got, err)
			}
		})
	}
}

func TestPostingJournalCodecRejectsInvalidRecordBounds(t *testing.T) {
	limits := journalLimitsForTest()
	codec := postingJournalCodec{limits: limits}
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	valid := postingJournalRecord{Revisions: []postingJournalEntry{{Revision: revision}}}
	raw, err := codec.Encode(valid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := codec.Decode(raw); err != nil {
		t.Fatalf("valid record decode: %v", err)
	}
	if _, err := codec.Encode(postingJournalRecord{}); !errors.Is(err, ErrPostingJournalMalformed) {
		t.Fatalf("empty record encode = %v", err)
	}
	tooMany := postingJournalRecord{Revisions: make([]postingJournalEntry, limits.revisions+1)}
	if _, err := codec.Encode(tooMany); !errors.Is(err, ErrPostingJournalMalformed) {
		t.Fatalf("excess revision encode = %v", err)
	}
	short := codec
	short.limits.recordBytes = len(raw) - 1
	if _, err := short.Decode(raw); !errors.Is(err, ErrPostingJournalMalformed) {
		t.Fatalf("oversized record decode = %v", err)
	}
	short.limits.recordBytes = len(raw)
	if _, err := short.Decode(raw); err != nil {
		t.Fatalf("exact record decode: %v", err)
	}
}

func TestPostingJournalCodecBoundsIdentityBeforeAllocation(t *testing.T) {
	limits := journalLimitsForTest()
	limits.recordBytes = postingJournalStaleReserve
	limits.identityBytes = limits.recordBytes
	codec := postingJournalCodec{limits: limits}
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, strings.Repeat("a", limits.identityBytes))
	record := postingJournalRecord{Revisions: []postingJournalEntry{{Revision: revision}}}
	if _, err := codec.Encode(record); !errors.Is(err, ErrPostingJournalIneligible) {
		t.Fatalf("identity over record budget = %v", err)
	}
	record.Revisions[0].Revision.Identity.ObservationID = "a"
	if _, err := codec.Encode(record); err != nil {
		t.Fatalf("identity within record budget: %v", err)
	}
}

func TestPostingJournalReplayPostingWriteFailureRetainsIntent(t *testing.T) {
	replay, engine := newReplayTest(t, journalLimitsForTest())
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	appendJournalTest(t, replay.journal, revision, true)
	replayStepTest(t, replay, revision.Identity.Owner, true)
	before := journalRecordTest(t, replay.journal, revision.Identity.Owner)
	usage := journalStatusTest(t, replay.journal)
	engine.putErrors[PostingsBucket] = errJournalInjected
	progressed, err := replay.step(t.Context(), revision.Identity.Owner)
	delete(engine.putErrors, PostingsBucket)
	after, statusErr := replay.journal.Status()
	if progressed || !errors.Is(err, errJournalInjected) ||
		!errors.Is(err, ErrPostingJournalFault) ||
		!errors.Is(statusErr, ErrPostingJournalFault) ||
		after != usage ||
		!reflect.DeepEqual(journalRecordTest(t, replay.journal, revision.Identity.Owner), before) ||
		replayHasPostingTest(t, replay, revision.Postings[0].WordHash, revision.Identity.Owner) {
		t.Fatalf(
			"posting write failure = %t, %v; status %+v, %v",
			progressed,
			err,
			after,
			statusErr,
		)
	}
	if progressed, err := replay.step(t.Context(), revision.Identity.Owner); progressed ||
		!errors.Is(err, ErrPostingJournalFault) {
		t.Fatalf("retry after uncertain posting write = %t, %v", progressed, err)
	}
	fresh := replayForJournalTest(t, openJournalTest(t, engine, journalLimitsForTest()))
	replayStepTest(t, fresh, revision.Identity.Owner, true)
	if !replayHasPostingTest(t, fresh, revision.Postings[0].WordHash, revision.Identity.Owner) {
		t.Fatal("reopened journal did not apply the retained posting")
	}
}

type journalStaleCancelObserver struct {
	PostingObserver
	cancel context.CancelFunc
}

func (o journalStaleCancelObserver) PostingPurged(tx *vault.Txn, word, owner yagomodel.Hash) error {
	if err := o.PostingObserver.PostingPurged(tx, word, owner); err != nil {
		return fmt.Errorf("purge reference before cancellation: %w", err)
	}
	o.cancel()
	return nil
}

func TestPostingJournalReplayStaleCancellationRetainsIntent(t *testing.T) {
	replay, _ := newReplayTest(t, journalLimitsForTest())
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	first, second := yagomodel.Hash("CCCCCCCCCCCC"), yagomodel.Hash("DDDDDDDDDDDD")
	replayStoreTest(
		t,
		replay,
		postingWithHashes(first, revision.Identity.Owner),
		postingWithHashes(second, revision.Identity.Owner),
	)
	appendJournalTest(t, replay.journal, revision, true)
	replayStepTest(t, replay, revision.Identity.Owner, true)
	before := journalRecordTest(t, replay.journal, revision.Identity.Owner)
	usage := journalStatusTest(t, replay.journal)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	replay.directory.observers[0] = journalStaleCancelObserver{
		replay.directory.observers[0],
		cancel,
	}
	progressed, err := replay.step(ctx, revision.Identity.Owner)
	after, statusErr := replay.journal.Status()
	if progressed || !errors.Is(err, context.Canceled) || !errors.Is(err, ErrPostingJournalFault) ||
		!errors.Is(statusErr, ErrPostingJournalFault) || after != usage ||
		!reflect.DeepEqual(journalRecordTest(t, replay.journal, revision.Identity.Owner), before) ||
		replayHasPostingTest(t, replay, first, revision.Identity.Owner) ||
		!replayHasPostingTest(t, replay, second, revision.Identity.Owner) {
		t.Fatalf("stale cancellation = %t, %v; status %+v, %v", progressed, err, after, statusErr)
	}
}

func TestPostingJournalReplayPrepareRefusesChangedOrUnreadableRecord(t *testing.T) {
	for _, failure := range []string{"none", "missing", "unreadable"} {
		t.Run(failure, func(t *testing.T) {
			assertPostingJournalPreparationRecord(t, failure)
		})
	}
}

func assertPostingJournalPreparationRecord(t *testing.T, failure string) {
	t.Helper()
	replay, engine := newReplayTest(t, journalLimitsForTest())
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	appendJournalTest(t, replay.journal, revision, true)
	before := journalRecordTest(t, replay.journal, revision.Identity.Owner)
	usage := journalStatusTest(t, replay.journal)
	owner := revision.Identity.Owner
	if failure == "missing" {
		owner = "CCCCCCCCCCCC"
	}
	if failure == "unreadable" {
		engine.readErrors[postingJournalBucket] = errJournalInjected
	}
	progressed, err := replay.prepare(t.Context(), owner, before.Revisions[0])
	delete(engine.readErrors, postingJournalBucket)
	after, statusErr := replay.journal.Status()
	if failure == "none" {
		if !progressed || err != nil || statusErr != nil || after != usage ||
			journalRecordTest(t, replay.journal, owner).Revisions[0].Phase != postingJournalApplying {
			t.Fatalf(
				"matching preparation = %t, %v; status %+v, %v",
				progressed,
				err,
				after,
				statusErr,
			)
		}
		return
	}
	want := vault.ErrCorruptValue
	if failure == "unreadable" {
		want = errJournalInjected
	}
	if progressed || !errors.Is(err, want) || !errors.Is(err, ErrPostingJournalFault) ||
		!errors.Is(statusErr, ErrPostingJournalFault) || after != usage ||
		!reflect.DeepEqual(journalRecordTest(t, replay.journal, revision.Identity.Owner), before) {
		t.Fatalf(
			"%s preparation = %t, %v; status %+v, %v",
			failure,
			progressed,
			err,
			after,
			statusErr,
		)
	}
}

func TestPostingJournalReplayRejectsChargeChange(t *testing.T) {
	for _, changed := range []bool{false, true} {
		replay, _ := newReplayTest(t, journalLimitsForTest())
		revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
		appendJournalTest(t, replay.journal, revision, true)
		before := journalRecordTest(t, replay.journal, revision.Identity.Owner)
		usage := journalStatusTest(t, replay.journal)
		next := before.Revisions[0]
		next.Phase = postingJournalApplying
		if changed {
			next.Revision.Identity.ObservationID += "x"
		}
		progressed, err := replay.journal.replayProgress(
			t.Context(),
			revision.Identity.Owner,
			before.Revisions[0],
			next,
		)
		after, statusErr := replay.journal.Status()
		if !changed {
			if !progressed || err != nil || statusErr != nil || after != usage {
				t.Fatalf(
					"unchanged charge = %t, %v; status %+v, %v",
					progressed,
					err,
					after,
					statusErr,
				)
			}
			continue
		}
		if progressed || !errors.Is(err, vault.ErrCorruptValue) ||
			!errors.Is(err, ErrPostingJournalFault) ||
			!errors.Is(statusErr, ErrPostingJournalFault) ||
			after != usage ||
			!reflect.DeepEqual(
				journalRecordTest(t, replay.journal, revision.Identity.Owner),
				before,
			) {
			t.Fatalf("changed charge = %t, %v; status %+v, %v", progressed, err, after, statusErr)
		}
	}
}

func TestPostingJournalReplayBoundariesRefuseCancellationAndFault(t *testing.T) {
	replay, _ := newReplayTest(t, journalLimitsForTest())
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	appendJournalTest(t, replay.journal, revision, true)
	entry := journalRecordTest(t, replay.journal, revision.Identity.Owner).Revisions[0]
	usage := journalStatusTest(t, replay.journal)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if progressed, err := replay.prepare(
		ctx,
		revision.Identity.Owner,
		entry,
	); progressed ||
		!errors.Is(err, context.Canceled) {
		t.Fatalf("canceled preparation = %t, %v", progressed, err)
	}
	called := false
	if err := replay.mutate(
		ctx,
		func(*vault.Txn, *bool) error { called = true; return nil },
	); !errors.Is(err, context.Canceled) ||
		called {
		t.Fatalf("canceled mutation = %v; called %t", err, called)
	}
	if status, err := replay.journal.Status(); err != nil || status != usage {
		t.Fatalf("cancellation changed journal = %+v, %v", status, err)
	}
	replayStepTest(t, replay, revision.Identity.Owner, true)
	replay.journal.mu.Lock()
	_ = replay.journal.latch(errJournalInjected)
	replay.journal.mu.Unlock()
	if progressed, err := replay.prepare(
		t.Context(),
		revision.Identity.Owner,
		entry,
	); progressed ||
		!errors.Is(err, ErrPostingJournalFault) {
		t.Fatalf("faulted preparation = %t, %v", progressed, err)
	}
	if err := replay.mutate(
		t.Context(),
		func(*vault.Txn, *bool) error { called = true; return nil },
	); !errors.Is(err, ErrPostingJournalFault) ||
		called {
		t.Fatalf("faulted mutation = %v; called %t", err, called)
	}
}

func TestPostingJournalReplayReturnsConcurrentFaultAfterCancellation(t *testing.T) {
	replay, _ := newReplayTest(t, journalLimitsForTest())
	err := replay.mutate(t.Context(), func(_ *vault.Txn, _ *bool) error {
		replay.journal.mu.Lock()
		_ = replay.journal.latch(errJournalInjected)
		replay.journal.mu.Unlock()
		return context.Canceled
	})
	if !errors.Is(err, ErrPostingJournalFault) || !errors.Is(err, errJournalInjected) {
		t.Fatalf("concurrent fault = %v", err)
	}
}

func TestPostingJournalAppendCancellationBeforeCommitIsRetryable(t *testing.T) {
	journal, _ := newJournalTest(t, journalLimitsForTest())
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	record := postingJournalRecord{Revisions: []postingJournalEntry{{Revision: revision}}}
	charge, err := journal.recordCharge(record)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	inserted, err := journal.commitAppend(ctx, revision.Identity.Owner, record, charge)
	if inserted || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled commit = %t, %v", inserted, err)
	}
	if status, err := journal.Status(); err != nil || status != (PostingJournalStatus{}) {
		t.Fatalf("canceled commit status = %+v, %v", status, err)
	}
	if found, err := journal.Lookup(
		t.Context(),
		revision.Identity,
		revision.Fingerprint,
	); found ||
		err != nil {
		t.Fatalf("canceled commit lookup = %t, %v", found, err)
	}
	appendJournalTest(t, journal, revision, true)
}

func TestPostingJournalCodecRejectsInvalidProgress(t *testing.T) {
	codec := postingJournalCodec{limits: journalLimitsForTest()}
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	valid := postingJournalRecord{Revisions: []postingJournalEntry{{
		Revision: revision, Phase: postingJournalApplying, Offset: len(revision.Postings),
	}}}
	if _, err := codec.Encode(valid); err != nil {
		t.Fatalf("valid progress: %v", err)
	}
	for _, offset := range []int{-1, len(revision.Postings) + 1} {
		invalid := valid
		invalid.Revisions = append([]postingJournalEntry(nil), valid.Revisions...)
		invalid.Revisions[0].Offset = offset
		if _, err := codec.Encode(invalid); !errors.Is(err, ErrPostingJournalMalformed) {
			t.Fatalf("invalid offset %d = %v", offset, err)
		}
	}
	invalid := valid
	invalid.Revisions = append([]postingJournalEntry(nil), valid.Revisions...)
	invalid.Revisions[0].Phase = postingJournalCompleted + 1
	if _, err := codec.Encode(invalid); !errors.Is(err, ErrPostingJournalMalformed) {
		t.Fatalf("invalid phase = %v", err)
	}
}

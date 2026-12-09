package rwi

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type journalConfirmationFunc func(context.Context, PostingJournalIdentity, [32]byte) (bool, error)

func (f journalConfirmationFunc) ConfirmPostingRevision(
	ctx context.Context,
	identity PostingJournalIdentity,
	fingerprint [32]byte,
) (bool, error) {
	return f(ctx, identity, fingerprint)
}

func confirmJournalRevision(context.Context, PostingJournalIdentity, [32]byte) (bool, error) {
	return true, nil
}

func completeJournalHeadTest(t *testing.T, journal *PostingJournal, owner yagomodel.Hash) {
	t.Helper()
	record := journalRecordTest(t, journal, owner)
	record.Revisions[0].Phase = postingJournalCompleted
	record.Revisions[0].Offset = len(record.Revisions[0].Revision.Postings)
	writeJournalProgressTest(t, journal, owner, record)
}

func journalStatusTest(t *testing.T, journal *PostingJournal) PostingJournalStatus {
	t.Helper()
	status, err := journal.Status()
	if err != nil {
		t.Fatalf("journal status: %v", err)
	}
	return status
}

func assertJournalRetirementTest(
	t *testing.T,
	journal *PostingJournal,
	owner yagomodel.Hash,
	confirmation PostingJournalConfirmation,
	want bool,
) {
	t.Helper()
	retired, err := journal.RetireCompleted(t.Context(), owner, confirmation)
	if err != nil || retired != want {
		t.Fatalf("retire completed = %t, %v; want %t, nil", retired, err, want)
	}
}

func TestPostingJournalRetirementNoProgressAndConfirmationErrors(t *testing.T) {
	journal, _ := newJournalTest(t, journalLimitsForTest())
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	calls := 0
	confirmation := journalConfirmationFunc(func(
		_ context.Context,
		identity PostingJournalIdentity,
		fingerprint [32]byte,
	) (bool, error) {
		calls++
		if !samePostingJournalIdentity(identity, revision.Identity) ||
			fingerprint != revision.Fingerprint {
			t.Errorf("confirmation input = %+v, %x", identity, fingerprint)
		}
		return false, nil
	})
	assertJournalRetirementTest(t, journal, revision.Identity.Owner, confirmation, false)
	appendJournalTest(t, journal, revision, true)
	before := journalStatusTest(t, journal)
	assertJournalRetirementTest(t, journal, revision.Identity.Owner, confirmation, false)
	if calls != 0 {
		t.Fatalf("confirmation called %d times for absent or incomplete head", calls)
	}
	completeJournalHeadTest(t, journal, revision.Identity.Owner)
	beforeRecord := journalRecordTest(t, journal, revision.Identity.Owner)
	assertJournalRetirementTest(t, journal, revision.Identity.Owner, confirmation, false)
	if calls != 1 || journalStatusTest(t, journal) != before ||
		!reflect.DeepEqual(journalRecordTest(t, journal, revision.Identity.Owner), beforeRecord) {
		t.Fatal("unconfirmed head changed the journal")
	}
	confirmationFailure := errors.New("confirmation unavailable")
	failure := journalConfirmationFunc(
		func(context.Context, PostingJournalIdentity, [32]byte) (bool, error) {
			return false, confirmationFailure
		},
	)
	retired, err := journal.RetireCompleted(t.Context(), revision.Identity.Owner, failure)
	if retired || !errors.Is(err, confirmationFailure) || errors.Is(err, ErrPostingJournalFault) {
		t.Fatalf("confirmation failure = %t, %v", retired, err)
	}
	if journalStatusTest(t, journal) != before ||
		!reflect.DeepEqual(journalRecordTest(t, journal, revision.Identity.Owner), beforeRecord) {
		t.Fatal("confirmation failure changed the journal")
	}
	assertJournalRetirementTest(
		t,
		journal,
		revision.Identity.Owner,
		journalConfirmationFunc(confirmJournalRevision),
		true,
	)
	assertJournalRetirementTest(t, journal, revision.Identity.Owner, confirmation, false)
	if status := journalStatusTest(t, journal); status != (PostingJournalStatus{}) || calls != 1 {
		t.Fatalf("empty journal = %+v, confirmation calls %d", status, calls)
	}
}

func TestPostingJournalRetirementPreservesTailAndExactCharge(t *testing.T) {
	journal, _ := newJournalTest(t, journalLimitsForTest())
	first := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	second := journalRevision(1, first.Identity.Owner, 2, "b")
	second.Postings[0].Properties["extra"] = "tail"
	other := journalRevision(2, "CCCCCCCCCCCC", 3, "c")
	for _, revision := range []PostingJournalRevision{first, second, other} {
		appendJournalTest(t, journal, revision, true)
	}
	completeJournalHeadTest(t, journal, first.Identity.Owner)
	before := journalRecordTest(t, journal, first.Identity.Owner)
	comparison, _ := newJournalTest(t, journalLimitsForTest())
	appendJournalTest(t, comparison, second, true)
	appendJournalTest(t, comparison, other, true)
	want := journalStatusTest(t, comparison)
	assertJournalRetirementTest(
		t,
		journal,
		first.Identity.Owner,
		journalConfirmationFunc(confirmJournalRevision),
		true,
	)
	after := journalRecordTest(t, journal, first.Identity.Owner)
	if len(after.Revisions) != 1 || !reflect.DeepEqual(after.Revisions[0], before.Revisions[1]) ||
		journalStatusTest(t, journal) != want {
		t.Fatalf(
			"retired tail = %+v; status %+v; want %+v",
			after,
			journalStatusTest(t, journal),
			want,
		)
	}
	assertJournalRetirementTest(
		t,
		journal,
		first.Identity.Owner,
		journalConfirmationFunc(confirmJournalRevision),
		false,
	)
	completeJournalHeadTest(t, journal, first.Identity.Owner)
	assertJournalRetirementTest(
		t,
		journal,
		first.Identity.Owner,
		journalConfirmationFunc(confirmJournalRevision),
		true,
	)
	otherOnly, _ := newJournalTest(t, journalLimitsForTest())
	appendJournalTest(t, otherOnly, other, true)
	if got, expected := journalStatusTest(
		t,
		journal,
	), journalStatusTest(
		t,
		otherOnly,
	); got != expected {
		t.Fatalf("last head charge = %+v; want %+v", got, expected)
	}
	assertJournalRetirementTest(
		t,
		journal,
		first.Identity.Owner,
		journalConfirmationFunc(confirmJournalRevision),
		false,
	)
}

type journalConfirmationInput struct {
	identity    PostingJournalIdentity
	fingerprint [32]byte
}

type journalRetirementResult struct {
	retired bool
	err     error
}

func waitingJournalConfirmation(
	entered chan<- journalConfirmationInput,
	release <-chan struct{},
) journalConfirmationFunc {
	return func(ctx context.Context, identity PostingJournalIdentity, fingerprint [32]byte) (bool, error) {
		entered <- journalConfirmationInput{identity: identity, fingerprint: fingerprint}
		select {
		case <-release:
			return true, nil
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
}

func startWaitingRetirement(
	t *testing.T,
	journal *PostingJournal,
	revision PostingJournalRevision,
) (chan struct{}, <-chan journalRetirementResult) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	entered := make(chan journalConfirmationInput, 1)
	release := make(chan struct{})
	result := make(chan journalRetirementResult, 1)
	go func() {
		retired, err := journal.RetireCompleted(
			ctx,
			revision.Identity.Owner,
			waitingJournalConfirmation(entered, release),
		)
		result <- journalRetirementResult{retired: retired, err: err}
	}()
	select {
	case input := <-entered:
		if !samePostingJournalIdentity(input.identity, revision.Identity) ||
			input.fingerprint != revision.Fingerprint {
			t.Fatalf("waiting confirmation input = %+v", input)
		}
	case <-ctx.Done():
		t.Fatal("confirmation did not start")
	}
	return release, result
}

func receiveJournalRetirement(
	t *testing.T,
	result <-chan journalRetirementResult,
) journalRetirementResult {
	t.Helper()
	select {
	case got := <-result:
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("retirement did not finish")
		return journalRetirementResult{}
	}
}

func TestPostingJournalRetirementAllowsAppendDuringConfirmation(t *testing.T) {
	journal, _ := newJournalTest(t, journalLimitsForTest())
	first := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	second := journalRevision(1, first.Identity.Owner, 2, "b")
	third := journalRevision(1, first.Identity.Owner, 3, "c")
	appendJournalTest(t, journal, first, true)
	completeJournalHeadTest(t, journal, first.Identity.Owner)
	release, result := startWaitingRetirement(t, journal, first)
	appended := make(chan error, 1)
	go func() {
		for _, revision := range []PostingJournalRevision{second, third} {
			inserted, err := journal.Append(t.Context(), revision)
			if err != nil || !inserted {
				appended <- fmt.Errorf("append while confirming: %t, %w", inserted, err)
				return
			}
		}
		appended <- nil
	}()
	select {
	case err := <-appended:
		if err != nil {
			close(release)
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("confirmation blocked append")
	}
	before := journalRecordTest(t, journal, first.Identity.Owner)
	comparison, _ := newJournalTest(t, journalLimitsForTest())
	appendJournalTest(t, comparison, second, true)
	appendJournalTest(t, comparison, third, true)
	want := journalStatusTest(t, comparison)
	close(release)
	got := receiveJournalRetirement(t, result)
	if !got.retired || got.err != nil {
		t.Fatalf("waiting retirement = %+v", got)
	}
	after := journalRecordTest(t, journal, first.Identity.Owner)
	if !reflect.DeepEqual(after.Revisions, before.Revisions[1:]) ||
		journalStatusTest(t, journal) != want {
		t.Fatalf(
			"appended tails = %+v; status %+v; want %+v",
			after,
			journalStatusTest(t, journal),
			want,
		)
	}
}

func TestPostingJournalRetirementRefusesChangedHead(t *testing.T) {
	for _, change := range []string{"absent", "identity", "fingerprint", "phase"} {
		t.Run(change, func(t *testing.T) {
			assertJournalRetirementChangedHead(t, change)
		})
	}
}

func assertJournalRetirementChangedHead(t *testing.T, change string) {
	t.Helper()
	journal, _ := newJournalTest(t, journalLimitsForTest())
	first := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	appendJournalTest(t, journal, first, true)
	completeJournalHeadTest(t, journal, first.Identity.Owner)
	release, result := startWaitingRetirement(t, journal, first)
	assertJournalRetirementTest(
		t, journal, first.Identity.Owner, journalConfirmationFunc(confirmJournalRevision), true,
	)
	var expected postingJournalRecord
	if change != "absent" {
		replacement := first
		switch change {
		case "identity":
			replacement.Identity.ObservationID = "b"
		case "fingerprint":
			replacement.Fingerprint[0]++
		}
		appendJournalTest(t, journal, replacement, true)
		if change != "phase" {
			completeJournalHeadTest(t, journal, first.Identity.Owner)
		}
		expected = journalRecordTest(t, journal, first.Identity.Owner)
	}
	before := journalStatusTest(t, journal)
	close(release)
	got := receiveJournalRetirement(t, result)
	if got.retired || got.err != nil || journalStatusTest(t, journal) != before {
		t.Fatalf(
			"changed head retirement = %+v; status %+v; want %+v",
			got, journalStatusTest(t, journal), before,
		)
	}
	if change != "absent" &&
		!reflect.DeepEqual(journalRecordTest(t, journal, first.Identity.Owner), expected) {
		t.Fatal("changed head was removed")
	}
}

func TestPostingJournalRetirementRefusesJournalFaultDuringConfirmation(t *testing.T) {
	journal, engine := newJournalTest(t, journalLimitsForTest())
	first := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	other := journalRevision(2, "CCCCCCCCCCCC", 2, "b")
	appendJournalTest(t, journal, first, true)
	completeJournalHeadTest(t, journal, first.Identity.Owner)
	before := journalRecordTest(t, journal, first.Identity.Owner)
	release, result := startWaitingRetirement(t, journal, first)
	engine.after = errJournalInjected
	inserted, err := journal.Append(t.Context(), other)
	if inserted || !errors.Is(err, ErrPostingJournalFault) || !errors.Is(err, errJournalInjected) {
		close(release)
		t.Fatalf("faulting append = %t, %v", inserted, err)
	}
	charged, statusErr := journal.Status()
	if !errors.Is(statusErr, ErrPostingJournalFault) {
		close(release)
		t.Fatalf("faulted status = %v", statusErr)
	}
	close(release)
	got := receiveJournalRetirement(t, result)
	afterStatus, afterErr := journal.Status()
	if got.retired || !errors.Is(got.err, ErrPostingJournalFault) || afterStatus != charged ||
		!errors.Is(afterErr, ErrPostingJournalFault) ||
		!reflect.DeepEqual(journalRecordTest(t, journal, first.Identity.Owner), before) {
		t.Fatalf("retirement after fault = %+v; status %+v, %v", got, afterStatus, afterErr)
	}
}

func TestPostingJournalRetirementReadFailureAndCancellation(t *testing.T) {
	for _, stage := range []string{"select", "recheck"} {
		for _, failure := range []string{"cancel", "read"} {
			t.Run(stage+"-"+failure, func(t *testing.T) {
				assertJournalRetirementReadFailure(t, stage, failure)
			})
		}
	}
}

func assertJournalRetirementReadFailure(t *testing.T, stage, failure string) {
	t.Helper()
	journal, engine := newJournalTest(t, journalLimitsForTest())
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	appendJournalTest(t, journal, revision, true)
	completeJournalHeadTest(t, journal, revision.Identity.Owner)
	beforeRecord := journalRecordTest(t, journal, revision.Identity.Owner)
	before := journalStatusTest(t, journal)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	inject := func() {
		if failure == "cancel" {
			cancel()
		} else {
			engine.view = errJournalInjected
		}
	}
	calls := 0
	confirmation := journalConfirmationFunc(
		func(context.Context, PostingJournalIdentity, [32]byte) (bool, error) {
			calls++
			if stage == "recheck" {
				inject()
			}
			return true, nil
		},
	)
	if stage == "select" {
		inject()
	}
	retired, err := journal.RetireCompleted(ctx, revision.Identity.Owner, confirmation)
	engine.view = nil
	after, statusErr := journal.Status()
	if retired || after != before ||
		!reflect.DeepEqual(journalRecordTest(t, journal, revision.Identity.Owner), beforeRecord) {
		t.Fatalf(
			"failed read changed journal = %t, %v; status %+v, %v",
			retired,
			err,
			after,
			statusErr,
		)
	}
	if stage == "select" && calls != 0 || stage == "recheck" && calls != 1 {
		t.Fatalf("confirmation calls at %s = %d", stage, calls)
	}
	if failure == "read" {
		if !errors.Is(err, errJournalInjected) || !errors.Is(err, ErrPostingJournalFault) ||
			!errors.Is(statusErr, ErrPostingJournalFault) {
			t.Fatalf("read failure did not fault: %v; %v", err, statusErr)
		}
		return
	}
	if !errors.Is(err, context.Canceled) || statusErr != nil {
		t.Fatalf("cancellation faulted journal: %v; %v", err, statusErr)
	}
	assertJournalRetirementTest(
		t,
		journal,
		revision.Identity.Owner,
		journalConfirmationFunc(confirmJournalRevision),
		true,
	)
}

func TestPostingJournalRetirementPreservesLiveReplayProgress(t *testing.T) {
	journal, _ := newJournalTest(t, journalLimitsForTest())
	replay := replayForJournalTest(t, journal)
	first := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	second := journalRevision(1, first.Identity.Owner, 2, "b")
	first.Postings = nil
	appendJournalTest(t, journal, first, true)
	appendJournalTest(t, journal, second, true)
	replayStepTest(t, replay, first.Identity.Owner, true)
	release, result := startWaitingRetirement(t, journal, first)
	replayStepTest(t, replay, first.Identity.Owner, true)
	replayStepTest(t, replay, first.Identity.Owner, true)
	before := journalRecordTest(t, journal, first.Identity.Owner)
	if len(before.Revisions) != 2 || before.Revisions[1].Phase != postingJournalApplying ||
		before.Revisions[1].Offset != len(second.Postings) {
		close(release)
		t.Fatalf("tail progress before retirement = %+v", before)
	}
	comparison, _ := newJournalTest(t, journalLimitsForTest())
	appendJournalTest(t, comparison, second, true)
	want := journalStatusTest(t, comparison)
	close(release)
	got := receiveJournalRetirement(t, result)
	after := journalRecordTest(t, journal, first.Identity.Owner)
	if !got.retired || got.err != nil ||
		!reflect.DeepEqual(after.Revisions, before.Revisions[1:]) ||
		journalStatusTest(t, journal) != want ||
		!replayHasPostingTest(t, replay, second.Postings[0].WordHash, first.Identity.Owner) {
		t.Fatalf("tail progress after retirement = %+v; result %+v", after, got)
	}
	replayStepTest(t, replay, first.Identity.Owner, true)
	replayStepTest(t, replay, first.Identity.Owner, false)
}

func TestPostingJournalRetirementStorageFailureRetainsCharge(t *testing.T) {
	for _, withTail := range []bool{false, true} {
		for _, failure := range []string{"mutation", "commit"} {
			t.Run(fmt.Sprintf("tail-%t-%s", withTail, failure), func(t *testing.T) {
				assertJournalRetirementStorageFailure(t, withTail, failure)
			})
		}
	}
}

func assertJournalRetirementStorageFailure(t *testing.T, withTail bool, failure string) {
	t.Helper()
	journal, engine := newJournalTest(t, journalLimitsForTest())
	first := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	appendJournalTest(t, journal, first, true)
	if withTail {
		appendJournalTest(t, journal, journalRevision(1, first.Identity.Owner, 2, "b"), true)
	}
	completeJournalHeadTest(t, journal, first.Identity.Owner)
	before := journalStatusTest(t, journal)
	switch {
	case failure == "commit":
		engine.after = errJournalInjected
	case withTail:
		engine.putErrors[postingJournalBucket] = errJournalInjected
	default:
		engine.deleteErrors[postingJournalBucket] = errJournalInjected
	}
	retired, err := journal.RetireCompleted(
		t.Context(), first.Identity.Owner, journalConfirmationFunc(confirmJournalRevision),
	)
	after, statusErr := journal.Status()
	if retired || !errors.Is(err, ErrPostingJournalFault) ||
		!errors.Is(err, errJournalInjected) || after != before ||
		!errors.Is(statusErr, ErrPostingJournalFault) {
		t.Fatalf(
			"failed retirement = %t, %v; status %+v, %v; want %+v",
			retired, err, after, statusErr, before,
		)
	}
	engine.after = nil
	delete(engine.putErrors, postingJournalBucket)
	delete(engine.deleteErrors, postingJournalBucket)
	retired, err = journal.RetireCompleted(
		t.Context(), first.Identity.Owner, journalConfirmationFunc(confirmJournalRevision),
	)
	if retired || !errors.Is(err, ErrPostingJournalFault) {
		t.Fatalf("retry after uncertain retirement = %t, %v", retired, err)
	}
}

func TestPostingJournalRetirementCallbackReplayChargesOnce(t *testing.T) {
	for _, withTail := range []bool{false, true} {
		t.Run(fmt.Sprintf("tail-%t", withTail), func(t *testing.T) {
			journal, engine := newJournalTest(t, journalLimitsForTest())
			first := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
			second := journalRevision(1, first.Identity.Owner, 2, "b")
			appendJournalTest(t, journal, first, true)
			if withTail {
				appendJournalTest(t, journal, second, true)
			}
			completeJournalHeadTest(t, journal, first.Identity.Owner)
			comparison, _ := newJournalTest(t, journalLimitsForTest())
			if withTail {
				appendJournalTest(t, comparison, second, true)
			}
			want := journalStatusTest(t, comparison)
			engine.replay = true
			assertJournalRetirementTest(
				t,
				journal,
				first.Identity.Owner,
				journalConfirmationFunc(confirmJournalRevision),
				true,
			)
			if got := journalStatusTest(t, journal); got != want {
				t.Fatalf("replayed retirement charge = %+v; want %+v", got, want)
			}
			if withTail {
				record := journalRecordTest(t, journal, first.Identity.Owner)
				if len(record.Revisions) != 1 ||
					!samePostingJournalIdentity(
						record.Revisions[0].Revision.Identity,
						second.Identity,
					) {
					t.Fatalf("replayed retirement tail = %+v", record)
				}
			} else {
				assertJournalRetirementTest(
					t,
					journal,
					first.Identity.Owner,
					journalConfirmationFunc(confirmJournalRevision),
					false,
				)
			}
		})
	}
}

type retirementCancelEngine struct {
	*journalTestEngine
	cancel     context.CancelFunc
	afterFirst bool
}

func (e *retirementCancelEngine) Update(ctx context.Context, fn func(vault.EngineTxn) error) error {
	if e.cancel == nil {
		return e.journalTestEngine.Update(ctx, fn)
	}
	cancel := e.cancel
	e.cancel = nil
	return e.journalTestEngine.Update(ctx, func(tx vault.EngineTxn) error {
		if e.afterFirst {
			if err := fn(tx); err != nil {
				return err
			}
		}
		cancel()
		return fn(tx)
	})
}

func TestPostingJournalRetirementCancellationAtCallback(t *testing.T) {
	for _, withTail := range []bool{false, true} {
		for _, afterFirst := range []bool{false, true} {
			t.Run(
				fmt.Sprintf("tail-%t-after-attempt-%t", withTail, afterFirst),
				func(t *testing.T) {
					assertJournalRetirementCancellation(t, withTail, afterFirst)
				},
			)
		}
	}
}

type journalVanishingEngine struct {
	*journalTestEngine
	vanish bool
}

type journalVanishingTxn struct{ vault.EngineTxn }

func (tx journalVanishingTxn) Bucket(name vault.Name) vault.EngineBucket {
	bucket := tx.EngineTxn.Bucket(name)
	if name == postingJournalBucket {
		return journalVanishingBucket{EngineBucket: bucket}
	}
	return bucket
}

type journalVanishingBucket struct{ vault.EngineBucket }

func (journalVanishingBucket) Get(vault.Key) []byte { return nil }

func (e *journalVanishingEngine) Update(ctx context.Context, fn func(vault.EngineTxn) error) error {
	if !e.vanish {
		return e.journalTestEngine.Update(ctx, fn)
	}
	e.vanish = false
	return e.journalTestEngine.Update(ctx, func(tx vault.EngineTxn) error {
		return fn(journalVanishingTxn{EngineTxn: tx})
	})
}

func TestPostingJournalRetirementMissingAtMutation(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(fmt.Sprintf("missing-%t", missing), func(t *testing.T) {
			assertJournalRetirementMissingAtMutation(t, missing)
		})
	}
}

func assertJournalRetirementMissingAtMutation(t *testing.T, missing bool) {
	t.Helper()
	engine := &journalVanishingEngine{
		journalTestEngine: &journalTestEngine{scriptedEngine: newScriptedEngine()},
	}
	storage, err := vault.New(engine)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := openPostingJournal(t.Context(), storage, journalLimitsForTest())
	if err != nil {
		t.Fatal(err)
	}
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	appendJournalTest(t, journal, revision, true)
	completeJournalHeadTest(t, journal, revision.Identity.Owner)
	before := journalStatusTest(t, journal)
	record := journalRecordTest(t, journal, revision.Identity.Owner)
	engine.vanish = missing
	retired, err := journal.RetireCompleted(
		t.Context(), revision.Identity.Owner, journalConfirmationFunc(confirmJournalRevision),
	)
	after, statusErr := journal.Status()
	if !missing {
		if !retired || err != nil || after != (PostingJournalStatus{}) || statusErr != nil {
			t.Fatalf("present retirement = %t, %v; status %+v, %v", retired, err, after, statusErr)
		}
		return
	}
	if retired || !errors.Is(err, ErrPostingJournalFault) ||
		!errors.Is(err, vault.ErrCorruptValue) ||
		after != before ||
		!errors.Is(statusErr, ErrPostingJournalFault) {
		t.Fatalf(
			"missing retirement = %t, %v; status %+v, %v; want %+v",
			retired,
			err,
			after,
			statusErr,
			before,
		)
	}
	if !reflect.DeepEqual(journalRecordTest(t, journal, revision.Identity.Owner), record) {
		t.Fatal("missing retirement changed the record")
	}
}

func assertJournalRetirementCancellation(t *testing.T, withTail, afterFirst bool) {
	t.Helper()
	engine := &retirementCancelEngine{
		journalTestEngine: &journalTestEngine{scriptedEngine: newScriptedEngine()},
	}
	storage, err := vault.New(engine)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := openPostingJournal(t.Context(), storage, journalLimitsForTest())
	if err != nil {
		t.Fatal(err)
	}
	first := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	appendJournalTest(t, journal, first, true)
	if withTail {
		appendJournalTest(t, journal, journalRevision(1, first.Identity.Owner, 2, "b"), true)
	}
	completeJournalHeadTest(t, journal, first.Identity.Owner)
	beforeRecord := journalRecordTest(t, journal, first.Identity.Owner)
	before := journalStatusTest(t, journal)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	engine.cancel = cancel
	engine.afterFirst = afterFirst
	retired, err := journal.RetireCompleted(
		ctx, first.Identity.Owner, journalConfirmationFunc(confirmJournalRevision),
	)
	after, statusErr := journal.Status()
	if retired || !errors.Is(err, context.Canceled) || after != before {
		t.Fatalf(
			"canceled retirement = %t, %v; status %+v, %v; want %+v",
			retired, err, after, statusErr, before,
		)
	}
	if afterFirst {
		if !errors.Is(err, ErrPostingJournalFault) ||
			!errors.Is(statusErr, ErrPostingJournalFault) {
			t.Fatalf("uncertain cancellation did not fault: %v; %v", err, statusErr)
		}
		retired, err = journal.RetireCompleted(
			t.Context(), first.Identity.Owner, journalConfirmationFunc(confirmJournalRevision),
		)
		if retired || !errors.Is(err, ErrPostingJournalFault) {
			t.Fatalf("retry after uncertain cancellation = %t, %v", retired, err)
		}
		return
	}
	if statusErr != nil ||
		!reflect.DeepEqual(journalRecordTest(t, journal, first.Identity.Owner), beforeRecord) {
		t.Fatalf("pre-mutation cancellation changed record or faulted: %v", statusErr)
	}
	assertJournalRetirementTest(
		t, journal, first.Identity.Owner, journalConfirmationFunc(confirmJournalRevision), true,
	)
}

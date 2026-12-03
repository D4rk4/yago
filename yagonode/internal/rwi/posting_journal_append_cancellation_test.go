package rwi

import (
	"context"
	"errors"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestPostingJournalAppendCancellationBeforeMutation(t *testing.T) {
	engine := &replayCancelEngine{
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
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	engine.cancel = cancel
	inserted, err := journal.Append(ctx, revision)
	if inserted || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled append = %t, %v", inserted, err)
	}
	status, err := journal.Status()
	if err != nil || status != (PostingJournalStatus{}) {
		t.Fatalf("canceled append status = %+v, %v", status, err)
	}
	found, err := journal.Lookup(t.Context(), revision.Identity, revision.Fingerprint)
	if err != nil || found {
		t.Fatalf("canceled append lookup = %t, %v", found, err)
	}
	appendJournalTest(t, journal, revision, true)
	status, err = journal.Status()
	if err != nil || status.Revisions != 1 || status.Bytes == 0 {
		t.Fatalf("retry status = %+v, %v", status, err)
	}
	found, err = journal.Lookup(t.Context(), revision.Identity, revision.Fingerprint)
	if err != nil || !found {
		t.Fatalf("retry lookup = %t, %v", found, err)
	}
}

type appendReplayCancelEngine struct {
	*journalTestEngine
	cancel context.CancelFunc
}

func (e *appendReplayCancelEngine) Update(
	ctx context.Context,
	fn func(vault.EngineTxn) error,
) error {
	return e.journalTestEngine.Update(ctx, func(tx vault.EngineTxn) error {
		if err := fn(tx); err != nil {
			return err
		}
		e.cancel()
		return fn(tx)
	})
}

func TestPostingJournalAppendCancellationOnCallbackReplayFaults(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	engine := &appendReplayCancelEngine{
		journalTestEngine: &journalTestEngine{scriptedEngine: newScriptedEngine()},
		cancel:            cancel,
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
	inserted, err := journal.Append(ctx, revision)
	if inserted || !errors.Is(err, context.Canceled) || !errors.Is(err, ErrPostingJournalFault) {
		t.Fatalf("replayed append = %t, %v", inserted, err)
	}
	status, err := journal.Status()
	if !errors.Is(err, ErrPostingJournalFault) || status.Revisions != 1 || status.Bytes == 0 {
		t.Fatalf("replayed append status = %+v, %v", status, err)
	}
	if _, err := journal.Lookup(t.Context(), revision.Identity, revision.Fingerprint); !errors.Is(
		err,
		ErrPostingJournalFault,
	) {
		t.Fatalf("lookup after uncertain append = %v", err)
	}
	if _, err := journal.Append(t.Context(), revision); !errors.Is(err, ErrPostingJournalFault) {
		t.Fatalf("retry after uncertain append = %v", err)
	}
}

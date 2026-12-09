package rwi

import (
	"context"
	"fmt"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type PostingJournalConfirmation interface {
	ConfirmPostingRevision(context.Context, PostingJournalIdentity, [32]byte) (bool, error)
}

type postingJournalHead struct {
	identity    PostingJournalIdentity
	fingerprint [32]byte
}

func (j *PostingJournal) RetireCompleted(
	ctx context.Context,
	owner yagomodel.Hash,
	confirmation PostingJournalConfirmation,
) (bool, error) {
	head, found, err := j.completedHead(ctx, owner)
	if err != nil || !found {
		return false, err
	}
	confirmed, err := confirmation.ConfirmPostingRevision(ctx, head.identity, head.fingerprint)
	if err != nil {
		return false, fmt.Errorf("confirm posting revision: %w", err)
	}
	if !confirmed {
		return false, nil
	}
	return j.retireConfirmed(ctx, owner, head)
}

func (j *PostingJournal) completedHead(
	ctx context.Context,
	owner yagomodel.Hash,
) (postingJournalHead, bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.fault != nil {
		return postingJournalHead{}, false, j.fault
	}
	if err := ctx.Err(); err != nil {
		return postingJournalHead{}, false, fmt.Errorf("select completed posting revision: %w", err)
	}
	record, found, err := j.read(vault.BackgroundRead(ctx), owner)
	if err != nil {
		return postingJournalHead{}, false, j.readError(err)
	}
	if !found || record.record.Revisions[0].Phase != postingJournalCompleted {
		return postingJournalHead{}, false, nil
	}
	revision := record.record.Revisions[0].Revision
	return postingJournalHead{
		identity:    revision.Identity,
		fingerprint: revision.Fingerprint,
	}, true, nil
}

func (j *PostingJournal) retireConfirmed(
	ctx context.Context,
	owner yagomodel.Hash,
	head postingJournalHead,
) (bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.fault != nil {
		return false, j.fault
	}
	if err := ctx.Err(); err != nil {
		return false, fmt.Errorf("retire posting revision: %w", err)
	}
	record, found, err := j.read(vault.BackgroundRead(ctx), owner)
	if err != nil {
		return false, j.readError(err)
	}
	if !found {
		return false, nil
	}
	entry := record.record.Revisions[0]
	if entry.Phase != postingJournalCompleted ||
		!samePostingJournalIdentity(entry.Revision.Identity, head.identity) ||
		entry.Revision.Fingerprint != head.fingerprint {
		return false, nil
	}
	before := postingJournalCharge(record.bytes, record.record)
	count := len(record.record.Revisions)
	record.record.Revisions = record.record.Revisions[1:]
	after := 0
	if count > 1 {
		bytes := record.bytes - record.firstEntry - postingJournalHeaderBytes(
			count,
		) + postingJournalHeaderBytes(
			count-1,
		)
		after = postingJournalCharge(bytes, record.record)
	}
	return j.commitRetirement(ctx, owner, record.record, before-after)
}

func (j *PostingJournal) commitRetirement(
	ctx context.Context,
	owner yagomodel.Hash,
	record postingJournalRecord,
	charge int,
) (bool, error) {
	attempted := false
	err := j.vault.Update(ctx, func(tx *vault.Txn) error {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("retire posting revision: %w", err)
		}
		attempted = true
		if len(record.Revisions) != 0 {
			return j.records.Put(tx, vault.Key(owner), postingJournalDecoded{record: record})
		}
		deleted, err := j.records.Delete(tx, vault.Key(owner))
		if err != nil {
			return fmt.Errorf("delete completed posting revision: %w", err)
		}
		if !deleted {
			return fmt.Errorf("%w: completed posting revision disappeared", vault.ErrCorruptValue)
		}
		return nil
	})
	if err != nil {
		if attempted {
			return false, j.latch(err)
		}
		return false, j.readError(err)
	}
	j.status.Revisions--
	j.status.Bytes -= charge
	return true, nil
}

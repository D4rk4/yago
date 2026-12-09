package rwi

import (
	"context"
	"fmt"
	"slices"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const postingJournalChunkBytes = 4 << 20

type postingJournalStaleQuery interface {
	StaleWords(
		context.Context,
		*vault.Txn,
		yagomodel.Hash,
		map[yagomodel.Hash]struct{},
		int,
	) ([]yagomodel.Hash, error)
}

type postingJournalReplay struct {
	journal   *PostingJournal
	directory postingDirectory
	stale     postingJournalStaleQuery
}

type postingJournalProgress struct {
	owner  yagomodel.Hash
	record postingJournalDecoded
	index  int
	next   postingJournalEntry
}

func (j *PostingJournal) Eligible(revision PostingJournalRevision) error {
	record := postingJournalRecord{Revisions: []postingJournalEntry{{Revision: revision}}}
	size, err := j.recordCharge(record)
	if err != nil {
		return err
	}
	if size > j.limits.recordBytes {
		return ErrPostingJournalIneligible
	}
	return nil
}

func (r *postingJournalReplay) step(ctx context.Context, owner yagomodel.Hash) (bool, error) {
	entry, end, found, err := r.journal.replayEntry(ctx, owner)
	if err != nil || !found {
		return false, err
	}
	switch entry.Phase {
	case postingJournalPending:
		return r.prepare(ctx, owner, entry)
	case postingJournalStalePrepared:
		if err := r.applyStale(ctx, owner, entry); err != nil {
			return false, err
		}
		return r.journal.replayProgress(ctx, owner, entry, postingJournalEntry{
			Revision: entry.Revision, Phase: postingJournalPending,
		})
	}
	return r.applyPostings(ctx, owner, entry, end)
}

func (j *PostingJournal) replayEntry(
	ctx context.Context,
	owner yagomodel.Hash,
) (postingJournalEntry, int, bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.fault != nil {
		return postingJournalEntry{}, 0, false, j.fault
	}
	if err := ctx.Err(); err != nil {
		return postingJournalEntry{}, 0, false, fmt.Errorf("select posting revision: %w", err)
	}
	record, found, err := j.read(vault.BackgroundRead(ctx), owner)
	if err != nil {
		return postingJournalEntry{}, 0, false, j.readError(err)
	}
	if found {
		for _, entry := range record.record.Revisions {
			if entry.Phase != postingJournalCompleted {
				return entry, record.chunkEnd, true, nil
			}
		}
	}
	return postingJournalEntry{}, 0, false, nil
}

func (r *postingJournalReplay) prepare(
	ctx context.Context,
	owner yagomodel.Hash,
	expected postingJournalEntry,
) (bool, error) {
	j := r.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.fault != nil {
		return false, j.fault
	}
	if err := ctx.Err(); err != nil {
		return false, fmt.Errorf("advance posting revision: %w", err)
	}
	live := make(map[yagomodel.Hash]struct{}, len(expected.Revision.Postings))
	for _, posting := range expected.Revision.Postings {
		live[posting.WordHash] = struct{}{}
	}
	attempted := false
	err := j.vault.Update(ctx, func(tx *vault.Txn) error {
		record, index, err := j.replayRecord(tx, owner, expected)
		if err != nil {
			return err
		}
		next, err := r.preparedEntry(ctx, tx, owner, expected, live)
		if err != nil {
			return err
		}
		return j.writeReplayProgress(
			ctx,
			tx,
			postingJournalProgress{owner, record, index, next},
			&attempted,
		)
	})
	return j.replayProgressResult(err, attempted)
}

func (r *postingJournalReplay) preparedEntry(
	ctx context.Context,
	tx *vault.Txn,
	owner yagomodel.Hash,
	entry postingJournalEntry,
	live map[yagomodel.Hash]struct{},
) (postingJournalEntry, error) {
	if len(entry.Revision.Postings) == 0 {
		entry.Phase = postingJournalCompleted
		return entry, nil
	}
	words, err := r.stale.StaleWords(ctx, tx, owner, live, postingJournalChunkWords)
	if err != nil {
		return postingJournalEntry{}, fmt.Errorf("query stale words: %w", err)
	}
	if len(words) == 0 {
		entry.Phase = postingJournalApplying
	} else {
		entry.Phase = postingJournalStalePrepared
		entry.Stale = slices.Clone(words)
	}
	return entry, nil
}

func (j *PostingJournal) replayRecord(
	tx *vault.Txn,
	owner yagomodel.Hash,
	expected postingJournalEntry,
) (postingJournalDecoded, int, error) {
	record, found, err := j.records.GetWithinSize(tx, vault.Key(owner), j.limits.recordBytes)
	if err != nil {
		return postingJournalDecoded{}, 0, fmt.Errorf("read replay record: %w", err)
	}
	if found {
		for index, entry := range record.record.Revisions {
			if entry.Phase == postingJournalCompleted {
				continue
			}
			if samePostingJournalIdentity(entry.Revision.Identity, expected.Revision.Identity) &&
				entry.Revision.Fingerprint == expected.Revision.Fingerprint &&
				entry.Phase == expected.Phase && entry.Offset == expected.Offset && slices.Equal(entry.Stale, expected.Stale) {
				return record, index, nil
			}
			break
		}
	}
	return postingJournalDecoded{}, 0, fmt.Errorf(
		"%w: replay progress changed",
		vault.ErrCorruptValue,
	)
}

func (j *PostingJournal) replayProgress(
	ctx context.Context,
	owner yagomodel.Hash,
	expected, next postingJournalEntry,
) (bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.fault != nil {
		return false, j.fault
	}
	if err := ctx.Err(); err != nil {
		return false, fmt.Errorf("advance posting revision: %w", err)
	}
	attempted := false
	err := j.vault.Update(ctx, func(tx *vault.Txn) error {
		record, index, err := j.replayRecord(tx, owner, expected)
		if err != nil {
			return err
		}
		return j.writeReplayProgress(
			ctx,
			tx,
			postingJournalProgress{owner, record, index, next},
			&attempted,
		)
	})
	return j.replayProgressResult(err, attempted)
}

func (j *PostingJournal) writeReplayProgress(
	ctx context.Context,
	tx *vault.Txn,
	progress postingJournalProgress,
	attempted *bool,
) error {
	before := postingJournalCharge(progress.record.bytes, progress.record.record)
	progress.record.record.Revisions[progress.index] = progress.next
	after, err := j.recordCharge(progress.record.record)
	if err != nil {
		return err
	}
	if after != before || after > j.limits.recordBytes {
		return fmt.Errorf("%w: replay charge", vault.ErrCorruptValue)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("advance posting revision: %w", err)
	}
	*attempted = true
	if err := j.records.Put(
		tx,
		vault.Key(progress.owner),
		postingJournalDecoded{record: progress.record.record},
	); err != nil {
		return fmt.Errorf("store posting progress: %w", err)
	}
	return nil
}

func (j *PostingJournal) replayProgressResult(err error, attempted bool) (bool, error) {
	if err == nil {
		return true, nil
	}
	if attempted {
		return false, j.latch(err)
	}
	return false, j.readError(err)
}

func (r *postingJournalReplay) applyStale(
	ctx context.Context,
	owner yagomodel.Hash,
	entry postingJournalEntry,
) error {
	return r.mutate(ctx, func(tx *vault.Txn, attempted *bool) error {
		for _, word := range entry.Stale {
			if err := ctx.Err(); err != nil {
				return fmt.Errorf("apply posting revision: %w", err)
			}
			*attempted = true
			if _, err := r.directory.PurgePosting(tx, word, owner); err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *postingJournalReplay) applyPostings(
	ctx context.Context,
	owner yagomodel.Hash,
	entry postingJournalEntry,
	end int,
) (bool, error) {
	if entry.Offset == len(entry.Revision.Postings) {
		next := entry
		next.Phase = postingJournalCompleted
		return r.journal.replayProgress(ctx, owner, entry, next)
	}
	err := r.mutate(ctx, func(tx *vault.Txn, attempted *bool) error {
		for _, posting := range entry.Revision.Postings[entry.Offset:end] {
			if err := ctx.Err(); err != nil {
				return fmt.Errorf("apply posting revision: %w", err)
			}
			*attempted = true
			if err := r.directory.postings.Put(
				tx,
				postingKey(posting.WordHash, owner),
				posting,
			); err != nil {
				return fmt.Errorf("store posting: %w", err)
			}
			if err := r.directory.observers.stored(tx, posting.WordHash, owner); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	next := entry
	next.Offset = end
	return r.journal.replayProgress(ctx, owner, entry, next)
}

func (r *postingJournalReplay) mutate(
	ctx context.Context,
	mutation func(*vault.Txn, *bool) error,
) error {
	if _, err := r.journal.Status(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("apply posting revision: %w", err)
	}
	attempted := false
	err := r.directory.vault.Update(ctx, func(tx *vault.Txn) error {
		return mutation(tx, &attempted)
	})
	if err == nil {
		return nil
	}
	r.journal.mu.Lock()
	defer r.journal.mu.Unlock()
	if attempted {
		if r.journal.fault != nil {
			return fmt.Errorf("%w: apply posting revision: %w", r.journal.fault, err)
		}
		return r.journal.latch(err)
	}
	if r.journal.fault != nil {
		return r.journal.fault
	}
	return r.journal.readError(err)
}

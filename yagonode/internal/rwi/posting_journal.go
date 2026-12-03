package rwi

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const postingJournalBucket vault.Name = "rwi_posting_journal"

var (
	ErrPostingJournalConflict   = errors.New("posting journal identity conflict")
	ErrPostingJournalOutOfOrder = errors.New("posting journal revision out of order")
	ErrPostingJournalIneligible = errors.New("posting revision exceeds journal format")
	ErrPostingJournalFull       = errors.New("posting journal is full")
	ErrPostingJournalMalformed  = errors.New("malformed posting journal revision")
	ErrPostingJournalFault      = errors.New("posting journal storage fault")
)

type PostingJournalIdentity struct {
	Source        [32]byte
	Owner         yagomodel.Hash
	ObservedAt    time.Time
	ObservationID string
}

type PostingJournalRevision struct {
	Identity    PostingJournalIdentity
	Fingerprint [32]byte
	Postings    []yagomodel.RWIPosting
}

type PostingJournalStatus struct {
	Revisions int
	Bytes     int
}

type postingJournalLimits struct {
	revisions     int
	bytes         int
	recordBytes   int
	identityBytes int
	pageSize      int
}

type PostingJournal struct {
	vault   *vault.Vault
	records *vault.Keyspace[postingJournalDecoded]
	limits  postingJournalLimits
	mu      sync.Mutex
	status  PostingJournalStatus
	fault   error
}

func OpenPostingJournal(ctx context.Context, v *vault.Vault) (*PostingJournal, error) {
	return openPostingJournal(ctx, v, postingJournalLimits{
		revisions: 512, bytes: 256 << 20, recordBytes: 8 << 20,
		identityBytes: 256, pageSize: 64,
	})
}

func openPostingJournal(
	ctx context.Context,
	v *vault.Vault,
	limits postingJournalLimits,
) (*PostingJournal, error) {
	if limits.revisions < 1 || limits.bytes < 1 ||
		limits.recordBytes < postingJournalStaleReserve ||
		limits.identityBytes < 1 ||
		limits.pageSize < 1 {
		return nil, fmt.Errorf("%w: limits", ErrPostingJournalMalformed)
	}
	records, err := vault.RegisterKeyspace(
		v,
		postingJournalBucket,
		postingJournalStorageCodec{limits: limits},
	)
	if err != nil {
		return nil, fmt.Errorf("register posting journal: %w", err)
	}
	journal := &PostingJournal{vault: v, records: records, limits: limits}
	if err := journal.reopen(ctx); err != nil {
		return nil, fmt.Errorf("reopen posting journal: %w", err)
	}
	return journal, nil
}

func (j *PostingJournal) Status() (PostingJournalStatus, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.status, j.fault
}

func (j *PostingJournal) Lookup(
	ctx context.Context,
	identity PostingJournalIdentity,
	fingerprint [32]byte,
) (bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.fault != nil {
		return false, j.fault
	}
	if err := ctx.Err(); err != nil {
		return false, fmt.Errorf("lookup posting revision: %w", err)
	}
	if err := validatePostingJournalEntry(
		postingJournalEntry{Revision: PostingJournalRevision{Identity: identity}},
		j.limits.identityBytes,
	); err != nil {
		return false, err
	}
	record, found, err := j.read(ctx, identity.Owner)
	if err != nil {
		return false, j.readError(err)
	}
	if !found {
		return false, nil
	}
	for _, entry := range record.record.Revisions {
		if samePostingJournalIdentity(entry.Revision.Identity, identity) {
			if entry.Revision.Fingerprint != fingerprint {
				return false, ErrPostingJournalConflict
			}
			return true, nil
		}
	}
	return false, nil
}

func (j *PostingJournal) Append(
	ctx context.Context,
	revision PostingJournalRevision,
) (bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.fault != nil {
		return false, j.fault
	}
	if err := ctx.Err(); err != nil {
		return false, fmt.Errorf("append posting revision: %w", err)
	}
	candidate := postingJournalRecord{Revisions: []postingJournalEntry{{Revision: revision}}}
	candidateBytes, err := j.recordCharge(candidate)
	if err != nil {
		return false, err
	}
	if candidateBytes > j.limits.recordBytes {
		return false, ErrPostingJournalIneligible
	}
	current, found, err := j.read(ctx, revision.Identity.Owner)
	if err != nil {
		return false, j.readError(err)
	}
	duplicate, err := checkPostingJournalRevision(current.record, revision)
	if err != nil || duplicate {
		return false, err
	}
	if j.status.Revisions >= j.limits.revisions {
		return false, ErrPostingJournalFull
	}
	oldBytes := 0
	charge := candidateBytes
	if found {
		oldBytes = postingJournalCharge(current.bytes, current.record)
		charge += postingJournalHeaderBytes(len(current.record.Revisions)+1) -
			postingJournalHeaderBytes(len(current.record.Revisions)) - postingJournalHeaderBytes(1)
	}
	if charge > j.limits.recordBytes-oldBytes || charge > j.limits.bytes-j.status.Bytes {
		return false, ErrPostingJournalFull
	}
	current.record.Revisions = append(current.record.Revisions, candidate.Revisions[0])
	return j.commitAppend(ctx, revision.Identity.Owner, current.record, charge)
}

func checkPostingJournalRevision(
	record postingJournalRecord,
	revision PostingJournalRevision,
) (bool, error) {
	for _, previous := range record.Revisions {
		if !samePostingJournalIdentity(previous.Revision.Identity, revision.Identity) {
			continue
		}
		if previous.Revision.Fingerprint != revision.Fingerprint ||
			!equalJournalPostings(previous.Revision.Postings, revision.Postings) {
			return false, ErrPostingJournalConflict
		}
		return true, nil
	}
	for index := len(record.Revisions) - 1; index >= 0; index-- {
		previous := record.Revisions[index].Revision.Identity
		if previous.Source != revision.Identity.Source {
			continue
		}
		if comparePostingJournalObservations(revision.Identity, previous) <= 0 {
			return false, ErrPostingJournalOutOfOrder
		}
		break
	}
	return false, nil
}

func (j *PostingJournal) commitAppend(
	ctx context.Context,
	owner yagomodel.Hash,
	record postingJournalRecord,
	charge int,
) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, fmt.Errorf("append posting revision: %w", err)
	}
	mutationAttempted := false
	err := j.vault.Update(ctx, func(tx *vault.Txn) error {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("append posting revision: %w", err)
		}
		mutationAttempted = true
		return j.records.Put(tx, vault.Key(owner), postingJournalDecoded{record: record})
	})
	if err != nil && !mutationAttempted {
		return false, j.readError(err)
	}
	j.status.Revisions++
	j.status.Bytes += charge
	if err != nil {
		return false, j.latch(err)
	}
	return true, nil
}

func (j *PostingJournal) read(
	ctx context.Context,
	owner yagomodel.Hash,
) (postingJournalDecoded, bool, error) {
	var decoded postingJournalDecoded
	var found bool
	err := j.vault.View(ctx, func(tx *vault.Txn) error {
		var err error
		decoded, found, err = j.records.GetWithinSize(tx, vault.Key(owner), j.limits.recordBytes)
		if err != nil {
			return fmt.Errorf("read posting journal record: %w", err)
		}
		return nil
	})
	if err != nil {
		return postingJournalDecoded{}, false, fmt.Errorf("read posting journal: %w", err)
	}
	if found {
		for _, entry := range decoded.record.Revisions {
			if entry.Revision.Identity.Owner != owner {
				return postingJournalDecoded{}, false, fmt.Errorf(
					"%w: record owner",
					vault.ErrCorruptValue,
				)
			}
		}
	}
	return decoded, found, nil
}

func (j *PostingJournal) recordCharge(record postingJournalRecord) (int, error) {
	encoded, err := (postingJournalCodec{limits: j.limits}).Encode(record)
	if err != nil {
		return 0, fmt.Errorf("measure posting journal record: %w", err)
	}
	return postingJournalCharge(len(encoded), record), nil
}

func postingJournalHeaderBytes(revisions int) int {
	var encoded [binary.MaxVarintLen64]byte
	return 1 + binary.PutUvarint(encoded[:], uint64(max(revisions, 0)))
}

func postingJournalCharge(encodedBytes int, record postingJournalRecord) int {
	charge := encodedBytes + len(record.Revisions)*postingJournalStaleReserve
	var encoded [binary.MaxVarintLen64]byte
	for _, entry := range record.Revisions {
		charge += binary.PutUvarint(encoded[:], uint64(len(entry.Revision.Postings)))
		charge -= binary.PutUvarint(encoded[:], uint64(max(entry.Offset, 0)))
		charge -= len(entry.Stale) * yagomodel.HashLength
		if len(entry.Stale) >= 128 {
			charge--
		}
	}
	return charge
}

func (j *PostingJournal) readError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return j.latch(err)
}

func (j *PostingJournal) latch(err error) error {
	j.fault = fmt.Errorf("%w: %w", ErrPostingJournalFault, err)
	return j.fault
}

func equalJournalPostings(left, right []yagomodel.RWIPosting) bool {
	return slices.EqualFunc(left, right, func(first, second yagomodel.RWIPosting) bool {
		return first.WordHash == second.WordHash && maps.Equal(first.Properties, second.Properties)
	})
}

func samePostingJournalIdentity(left, right PostingJournalIdentity) bool {
	return left.Source == right.Source && left.Owner == right.Owner &&
		left.ObservedAt.Equal(right.ObservedAt) &&
		left.ObservationID == right.ObservationID
}

func comparePostingJournalObservations(left, right PostingJournalIdentity) int {
	if left.ObservedAt.Before(right.ObservedAt) {
		return -1
	}
	if left.ObservedAt.After(right.ObservedAt) {
		return 1
	}
	if left.ObservationID < right.ObservationID {
		return -1
	}
	if left.ObservationID > right.ObservationID {
		return 1
	}
	return 0
}

func (j *PostingJournal) reopen(ctx context.Context) error {
	var after vault.Key
	for {
		var page vault.BucketKeyPage
		err := j.vault.View(ctx, func(tx *vault.Txn) error {
			var err error
			page, err = tx.ReadBucketKeyPage(postingJournalBucket, after, j.limits.pageSize)
			if err != nil {
				return fmt.Errorf("read posting journal keys: %w", err)
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("read posting journal page: %w", err)
		}
		for _, key := range page.Keys {
			if err := j.reopenRecord(ctx, key); err != nil {
				return err
			}
		}
		if !page.More {
			return nil
		}
		after = page.Keys[len(page.Keys)-1]
	}
}

func (j *PostingJournal) reopenRecord(ctx context.Context, key vault.Key) error {
	owner, err := yagomodel.ParseHash(string(key))
	if err != nil {
		return fmt.Errorf("%w: journal key: %w", vault.ErrCorruptValue, err)
	}
	record, found, err := j.read(ctx, owner)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("%w: journal record disappeared", vault.ErrCorruptValue)
	}
	charge := postingJournalCharge(record.bytes, record.record)
	if charge > j.limits.recordBytes ||
		len(record.record.Revisions) > j.limits.revisions-j.status.Revisions ||
		charge > j.limits.bytes-j.status.Bytes {
		return fmt.Errorf("%w: journal usage exceeds limits", vault.ErrCorruptValue)
	}
	j.status.Revisions += len(record.record.Revisions)
	j.status.Bytes += charge
	return nil
}

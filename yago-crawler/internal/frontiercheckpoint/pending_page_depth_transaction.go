package frontiercheckpoint

import (
	"bytes"
	"errors"
	"fmt"

	bolt "go.etcd.io/bbolt"
)

var errPendingPageDepthUnchanged = errors.New("pending page depth is unchanged")

type pendingPageDepthDiscard struct {
	provenance   []byte
	prefix       []byte
	maximumDepth int
	after        []byte
	discarded    uint64
	complete     bool
}

func (discard *pendingPageDepthDiscard) apply(transaction *bolt.Tx) error {
	record, err := requiredRunRecord(transaction, discard.provenance)
	if err != nil {
		return err
	}
	if err := validatePendingPageBudget(record); err != nil {
		return err
	}
	buckets, err := loadCheckpointBuckets(transaction)
	if err != nil {
		return err
	}
	scan, err := pendingPageURLsBeyondDepth(
		buckets.pages,
		discard.prefix,
		discard.after,
		discard.maximumDepth,
	)
	if err != nil {
		return err
	}
	discard.after = scan.after
	discard.complete = scan.complete
	if len(scan.pages) == 0 {
		return errPendingPageDepthUnchanged
	}
	pageURLs := make([]string, 0, len(scan.pages))
	for _, page := range scan.pages {
		position := buckets.pagePositions.Get(childRowKey(discard.prefix, page.url))
		if !bytes.Equal(position, sequenceValue(page.sequence)) {
			return fmt.Errorf("%w: page position mismatch", ErrCorruptCheckpoint)
		}
		pageURLs = append(pageURLs, page.url)
	}
	removed := uint64(0)
	if err := removePendingPageBudgetRows(
		buckets,
		discard.prefix,
		pageURLs,
		&removed,
	); err != nil {
		return err
	}
	if removed != uint64(len(pageURLs)) || removed > record.Pending {
		return fmt.Errorf("%w: pending page depth removal is incomplete", ErrCorruptCheckpoint)
	}
	record.Pending -= removed
	record.BudgetDiscardedPages += removed
	markCompletion(&record, buckets.pages, discard.prefix)
	discard.discarded = removed

	return writeRunRecord(transaction, discard.provenance, record)
}

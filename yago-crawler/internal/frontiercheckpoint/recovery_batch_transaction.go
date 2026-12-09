package frontiercheckpoint

import (
	"fmt"

	bolt "go.etcd.io/bbolt"
)

func loadRecoveryPageBatch(
	transaction *bolt.Tx,
	provenance []byte,
	request recoveryPageRead,
	dropRetired bool,
) (RecoveryPageBatch, error) {
	record, err := requiredRunRecord(transaction, provenance)
	if err != nil {
		return RecoveryPageBatch{}, err
	}
	if request.upper > record.NextSequence {
		return RecoveryPageBatch{}, fmt.Errorf(
			"%w: recovery boundary exceeds run sequence",
			ErrCorruptCheckpoint,
		)
	}
	buckets, err := loadCheckpointBuckets(transaction)
	if err != nil {
		return RecoveryPageBatch{}, err
	}
	request.buckets = buckets
	request.record = &record
	request.dropRetired = dropRetired
	batch, err := readRecoveryPageBatch(request)
	if err != nil || batch.RetiredPages == 0 {
		return batch, err
	}
	markCompletion(&record, buckets.pages, request.prefix)
	return batch, writeRunRecord(transaction, provenance, record)
}

func recoveryBatchHasRetiredPages(batch RecoveryPageBatch) bool {
	for _, page := range batch.Pages {
		if batch.HostStates[page.Host].Retired {
			return true
		}
	}
	return false
}

package frontiercheckpoint

import (
	"fmt"

	bolt "go.etcd.io/bbolt"
)

type boundedSnapshotRead struct {
	provenance []byte
	prefix     []byte
	limit      int
}

func loadBoundedSnapshot(
	transaction *bolt.Tx,
	read boundedSnapshotRead,
	dropRetired bool,
) (Snapshot, error) {
	record, err := requiredRunRecord(transaction, read.provenance)
	if err != nil {
		return Snapshot{}, err
	}
	buckets, err := loadCheckpointBuckets(transaction)
	if err != nil {
		return Snapshot{}, err
	}
	if err := validateBoundedRunRecord(transaction, read.prefix, record); err != nil {
		return Snapshot{}, err
	}
	batch, err := readRecoveryPageBatch(recoveryPageRead{
		buckets:     buckets,
		prefix:      read.prefix,
		upper:       record.NextSequence,
		limit:       read.limit,
		dropRetired: dropRetired,
		record:      &record,
	})
	if err != nil {
		return Snapshot{}, err
	}
	if batch.Complete && uint64(len(batch.Pages)) != record.Pending {
		return Snapshot{}, fmt.Errorf(
			"%w: pending total does not match outstanding pages",
			ErrCorruptCheckpoint,
		)
	}
	if batch.RetiredPages > 0 {
		markCompletion(&record, buckets.pages, read.prefix)
		err = writeRunRecord(transaction, read.provenance, record)
	}
	snapshot := snapshotFromRecord(record)
	snapshot.Visited = nil
	snapshot.HostStates = batch.HostStates
	snapshot.Outstanding = batch.Pages
	snapshot.RecoveryBounded = true
	snapshot.RecoveryCursor = batch.Cursor
	snapshot.RecoveryUpper = record.NextSequence
	snapshot.RecoveryComplete = batch.Complete
	snapshot.SeedLength = record.SeedLength

	return snapshot, err
}

func snapshotHasRetiredPages(snapshot Snapshot) bool {
	return recoveryBatchHasRetiredPages(RecoveryPageBatch{
		Pages:      snapshot.Outstanding,
		HostStates: snapshot.HostStates,
	})
}

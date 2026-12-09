package shardvault

import (
	"fmt"

	bolt "go.etcd.io/bbolt"
)

const rootRecordConflictBucket = "__root_record_conflicts__"

var (
	createRootRecordConflicts = (*bolt.Tx).CreateBucketIfNotExists
	storeRootRecordConflict   = (*bolt.Bucket).Put
)

func (engine *engine) setAsideRootRecordConflicts(conflicts []*quarantinedRootRecord) error {
	for shard, database := range engine.shards {
		held := make([]*quarantinedRootRecord, 0)
		for _, record := range conflicts {
			if record.source == shard {
				held = append(held, record)
			}
		}
		if len(held) == 0 {
			continue
		}
		if err := setAsideRootRecords(database, held); err != nil {
			return fmt.Errorf("set aside shard %d root record conflicts: %w", shard+1, err)
		}
	}

	return nil
}

func setAsideRootRecords(database *bolt.DB, records []*quarantinedRootRecord) error {
	err := database.Update(func(tx *bolt.Tx) error {
		quarantine, err := createRootRecordQuarantine(tx, []byte(rootRecordQuarantineBucket))
		if err != nil {
			return fmt.Errorf("open root record quarantine: %w", err)
		}
		conflicts, err := createRootRecordConflicts(tx, []byte(rootRecordConflictBucket))
		if err != nil {
			return fmt.Errorf("create root record conflicts: %w", err)
		}
		for _, record := range records {
			if err := storeRootRecordConflict(
				conflicts,
				record.identity,
				record.envelope,
			); err != nil {
				return fmt.Errorf("keep root record conflict: %w", err)
			}
			if err := deleteRootRecordQuarantine(quarantine, record.identity); err != nil {
				return fmt.Errorf("release root record conflict: %w", err)
			}
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("commit root record conflicts: %w", err)
	}

	return syncRecoveryDatabase(database)
}

package shardvault

import (
	"errors"
	"fmt"

	bolt "go.etcd.io/bbolt"
	boltErrors "go.etcd.io/bbolt/errors"
)

type shardShutdownOperations struct {
	checkpoint     func(*bolt.DB) error
	saveWordFilter func(int, *bolt.DB)
	sync           func(*bolt.DB) error
	close          func(*bolt.DB) error
}

func (e *engine) Close() error {
	e.stopShardMappingExtensions()
	e.stopWordFilterMaintenance()
	e.lifecycle.Lock()
	defer e.lifecycle.Unlock()
	e.globalGate.Lock()
	defer e.globalGate.Unlock()

	return closeShardDatabases(
		e.shards,
		e.deferFsync.Load(),
		shardShutdownOperations{
			checkpoint:     checkpointShardFreelist,
			saveWordFilter: e.saveWordFilter,
			sync:           syncDB,
			close:          closeDB,
		},
	)
}

func closeShardDatabases(
	shards []*bolt.DB,
	deferredFsync bool,
	operations shardShutdownOperations,
) error {
	failures := make([]error, 0)
	checkpointed := make([]bool, len(shards))
	for shard, database := range shards {
		err := checkpointClosingShard(shard, database, deferredFsync, operations)
		checkpointed[shard] = err == nil
		if err != nil {
			failures = append(failures, err)
		}
	}
	for shard, database := range shards {
		if checkpointed[shard] && operations.saveWordFilter != nil {
			operations.saveWordFilter(shard, database)
		}
	}
	for shard, database := range shards {
		if err := wrapCloseError(operations.close(database)); err != nil {
			failures = append(failures, fmt.Errorf("shard %d: %w", shard, err))
		}
	}

	return errors.Join(failures...)
}

func checkpointClosingShard(
	shard int, database *bolt.DB, deferredFsync bool, operations shardShutdownOperations,
) error {
	database.NoSync = false
	database.NoFreelistSync = false
	err := operations.checkpoint(database)
	if err == nil {
		return nil
	}
	if errors.Is(err, boltErrors.ErrMaxSizeReached) {
		err = &ShardMappingLimitError{shard: shard, cause: err}
	}
	failure := fmt.Errorf("checkpoint shard %d: %w", shard, err)
	if deferredFsync {
		if syncErr := operations.sync(database); syncErr != nil {
			return errors.Join(
				failure,
				fmt.Errorf("sync shard %d after checkpoint failure: %w", shard, syncErr),
			)
		}
	}
	return failure
}

func checkpointShardFreelist(database *bolt.DB) error {
	if err := database.Update(func(*bolt.Tx) error { return nil }); err != nil {
		return fmt.Errorf("persist freelist: %w", err)
	}

	return nil
}

func wrapCloseError(err error) error {
	if err != nil {
		return fmt.Errorf("close storage: %w", err)
	}

	return nil
}

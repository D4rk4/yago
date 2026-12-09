package shardvault

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	bolt "go.etcd.io/bbolt"
	boltErrors "go.etcd.io/bbolt/errors"
)

const vaultShardFreelistsCheckpointedMessage = "vault shard freelists checkpointed"

type shardShutdownOperations struct {
	checkpoint     func(int, *bolt.DB) (bool, error)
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

	err := closeShardDatabases(
		e.shards,
		e.deferFsync.Load(),
		shardShutdownOperations{
			checkpoint:     e.checkpointShutdownShard,
			saveWordFilter: e.saveWordFilter,
			sync:           syncDB,
			close:          closeDB,
		},
	)
	if err == nil {
		slog.InfoContext(
			context.Background(),
			vaultShardFreelistsCheckpointedMessage,
			slog.Int("shards", len(e.shards)),
		)
	}

	return err
}

func closeShardDatabases(
	shards []*bolt.DB,
	deferredFsync bool,
	operations shardShutdownOperations,
) error {
	failures := make([]error, 0)
	stamped := make([]bool, len(shards))
	for shard, database := range shards {
		var err error
		stamped[shard], err = checkpointClosingShard(shard, database, deferredFsync, operations)
		if err != nil {
			failures = append(failures, err)
		}
	}
	for shard, database := range shards {
		if stamped[shard] {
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
) (bool, error) {
	database.NoSync = false
	database.NoFreelistSync = false
	stamped, err := operations.checkpoint(shard, database)
	if err == nil {
		return stamped, nil
	}
	if errors.Is(err, boltErrors.ErrMaxSizeReached) {
		err = &ShardMappingLimitError{shard: shard, cause: err}
	}
	failure := fmt.Errorf("checkpoint shard %d: %w", shard, err)
	if deferredFsync {
		if syncErr := operations.sync(database); syncErr != nil {
			return false, errors.Join(
				failure,
				fmt.Errorf("sync shard %d after checkpoint failure: %w", shard, syncErr),
			)
		}
	}
	return false, failure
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

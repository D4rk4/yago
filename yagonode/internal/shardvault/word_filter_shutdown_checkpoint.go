package shardvault

import (
	"context"
	"log/slog"

	bolt "go.etcd.io/bbolt"
)

func (e *engine) checkpointShutdownShard(shard int, database *bolt.DB) (bool, error) {
	if e.wordFilterSaveEligible(shard) {
		err := saveWordFilterGeneration(database)
		if err == nil {
			return true, nil
		}
		slog.WarnContext(context.Background(), wordFilterSaveFailure,
			slog.Int("shard", shard+1), slog.Any("error", err))
	}
	return false, checkpointShardFreelist(database)
}

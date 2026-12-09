package shardvault

import (
	"context"
	"log/slog"

	bolt "go.etcd.io/bbolt"
)

const shardReopenCheckpointFailure = "vault shard checkpoint before reopen failed"

func checkpointShardBeforeReopen(index int, database *bolt.DB) {
	database.NoSync = false
	database.NoFreelistSync = false
	if err := checkpointShardFreelist(database); err != nil {
		slog.WarnContext(context.Background(), shardReopenCheckpointFailure,
			slog.Int("shard", index), slog.Any("error", err))
	}
}

func closeCopiedShard(database *bolt.DB) error {
	database.NoFreelistSync = false
	if err := checkpointShardFreelist(database); err != nil {
		_ = database.Close()
		return err
	}
	return closeDB(database)
}

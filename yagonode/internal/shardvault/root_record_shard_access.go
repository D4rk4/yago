package shardvault

import (
	"context"
	"fmt"

	bolt "go.etcd.io/bbolt"
)

func (e *engine) withShard(ctx context.Context, index int, use func(*bolt.DB) error) error {
	sequence := e.shardLeases.sequence()
	if err := e.shardLeases.acquireShared(ctx, index, sequence); err != nil {
		return err
	}
	defer e.shardLeases.releaseShared(index)
	e.globalGate.RLock()
	database := e.shards[index]
	failure := e.shardFailures[index]
	e.globalGate.RUnlock()
	if failure != nil {
		return fmt.Errorf("access shard %d: %w", index, failure)
	}
	return use(database)
}

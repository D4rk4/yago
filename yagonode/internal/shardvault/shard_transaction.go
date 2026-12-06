package shardvault

import (
	"context"
	"fmt"

	bolt "go.etcd.io/bbolt"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type shardMaintenanceWaitError struct {
	shard   int
	context context.Context
}

func (wait *shardMaintenanceWaitError) Error() string {
	return fmt.Sprintf("shard %d maintenance in progress", wait.shard)
}

func (e *engine) waitForShard(ctx context.Context, waiting *shardMaintenanceWaitError) error {
	waitCtx := ctx
	if waiting.context != nil {
		var cancel context.CancelFunc
		waitCtx, cancel = context.WithCancel(ctx)
		stop := context.AfterFunc(waiting.context, cancel)
		defer cancel()
		defer stop()
		if err := waiting.context.Err(); err != nil {
			return fmt.Errorf("acquire shard %d lease: %w", waiting.shard, err)
		}
	}
	sequence := e.shardLeases.sequence()
	if err := e.shardLeases.acquireShared(waitCtx, waiting.shard, sequence); err != nil {
		if waiting.context != nil && ctx.Err() == nil && waiting.context.Err() != nil {
			return fmt.Errorf("acquire shard %d lease: %w", waiting.shard, waiting.context.Err())
		}
		return err
	}
	e.shardLeases.releaseShared(waiting.shard)
	return nil
}

func (e *engine) newShardTxn(ctx context.Context, writable, tryLocks bool) *shardTxn {
	return &shardTxn{
		engine:   e,
		ctx:      ctx,
		writable: writable,
		tryLocks: tryLocks,
		sequence: e.shardLeases.sequence(),
	}
}

func (e *engine) shardCount() int {
	e.globalGate.RLock()
	defer e.globalGate.RUnlock()
	return len(e.shards)
}

func (e *engine) routingSnapshot() layoutManifest {
	e.globalGate.RLock()
	routing := layoutManifest{Level: e.level, Split: e.split}
	e.globalGate.RUnlock()
	return routing
}

func (t *shardTxn) context() context.Context {
	if t.ctx == nil {
		return context.Background()
	}
	return t.ctx
}

func (t *shardTxn) release() {
	t.rollback()
	t.releaseLocks()
}

func (t *shardTxn) leaseShard(index int) error {
	return t.leaseShardContext(t.context(), index)
}

func (t *shardTxn) leaseShardContext(ctx context.Context, index int) error {
	for _, leased := range t.leased {
		if leased == index {
			return nil
		}
	}
	if t.writable {
		if !t.engine.shardLeases.tryShared(index, t.sequence) {
			return &shardMaintenanceWaitError{shard: index, context: ctx}
		}
	} else if err := t.engine.shardLeases.acquireShared(ctx, index, t.sequence); err != nil {
		return err
	}
	t.leased = append(t.leased, index)
	return nil
}

func (t *shardTxn) pinShardSet() (int, error) {
	for {
		count := t.engine.shardCount()
		for index := 0; index < count; index++ {
			if err := t.leaseShard(index); err != nil {
				return 0, err
			}
		}
		if count == t.engine.shardCount() {
			return count, nil
		}
	}
}

func (t *shardTxn) shardForKey(name vault.Name, key vault.Key) (*bolt.Tx, error) {
	for {
		t.engine.globalGate.RLock()
		shard := t.engine.route(name, key)
		t.engine.globalGate.RUnlock()
		tx, err := t.shard(shard)
		if err != nil {
			return nil, err
		}
		t.engine.globalGate.RLock()
		current := t.engine.route(name, key)
		t.engine.globalGate.RUnlock()
		if current == shard {
			return tx, nil
		}
	}
}

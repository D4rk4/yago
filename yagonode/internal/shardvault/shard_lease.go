package shardvault

import (
	"context"
	"fmt"
	"slices"
	"sync"
)

type shardLease struct {
	readers   int
	exclusive bool
	intents   []uint64
}

type shardLeaseSet struct {
	lock    sync.Mutex
	next    uint64
	changed chan struct{}
	shards  [maxShards]shardLease
}

func (leases *shardLeaseSet) sequence() uint64 {
	leases.lock.Lock()
	defer leases.lock.Unlock()
	leases.next++
	return leases.next
}

func (leases *shardLeaseSet) intent(index int) uint64 {
	leases.lock.Lock()
	defer leases.lock.Unlock()
	leases.next++
	intent := leases.next
	leases.shards[index].intents = append(leases.shards[index].intents, intent)
	leases.notifyLocked()
	return intent
}

func (leases *shardLeaseSet) acquireShared(ctx context.Context, index int, sequence uint64) error {
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("acquire shard %d lease: %w", index, err)
		}
		leases.lock.Lock()
		shard := &leases.shards[index]
		if !shard.exclusive && (len(shard.intents) == 0 || sequence < shard.intents[0]) {
			shard.readers++
			leases.lock.Unlock()
			return nil
		}
		changed := leases.changedLocked()
		leases.lock.Unlock()
		select {
		case <-ctx.Done():
			return fmt.Errorf("acquire shard %d lease: %w", index, ctx.Err())
		case <-changed:
		}
	}
}

func (leases *shardLeaseSet) tryShared(index int, sequence uint64) bool {
	leases.lock.Lock()
	defer leases.lock.Unlock()
	shard := &leases.shards[index]
	if shard.exclusive || len(shard.intents) > 0 && sequence >= shard.intents[0] {
		return false
	}
	shard.readers++
	return true
}

func (leases *shardLeaseSet) releaseShared(index int) {
	leases.lock.Lock()
	leases.shards[index].readers--
	leases.notifyLocked()
	leases.lock.Unlock()
}

func (leases *shardLeaseSet) acquireExclusive(ctx context.Context, index int, intent uint64) error {
	for {
		if err := ctx.Err(); err != nil {
			leases.cancelIntent(index, intent)
			return fmt.Errorf("acquire shard %d maintenance: %w", index, err)
		}
		leases.lock.Lock()
		shard := &leases.shards[index]
		if !shard.exclusive && shard.readers == 0 && len(shard.intents) > 0 &&
			shard.intents[0] == intent {
			shard.exclusive = true
			leases.lock.Unlock()
			return nil
		}
		changed := leases.changedLocked()
		leases.lock.Unlock()
		select {
		case <-ctx.Done():
			leases.cancelIntent(index, intent)
			return fmt.Errorf("acquire shard %d maintenance: %w", index, ctx.Err())
		case <-changed:
		}
	}
}

func (leases *shardLeaseSet) releaseExclusive(index int, intent uint64) {
	leases.lock.Lock()
	shard := &leases.shards[index]
	shard.exclusive = false
	shard.intents = slices.DeleteFunc(
		shard.intents,
		func(candidate uint64) bool { return candidate == intent },
	)
	leases.notifyLocked()
	leases.lock.Unlock()
}

func (leases *shardLeaseSet) cancelIntent(index int, intent uint64) {
	leases.lock.Lock()
	shard := &leases.shards[index]
	shard.intents = slices.DeleteFunc(
		shard.intents,
		func(candidate uint64) bool { return candidate == intent },
	)
	leases.notifyLocked()
	leases.lock.Unlock()
}

func (leases *shardLeaseSet) changedLocked() chan struct{} {
	if leases.changed == nil {
		leases.changed = make(chan struct{})
	}
	return leases.changed
}

func (leases *shardLeaseSet) notifyLocked() {
	if leases.changed != nil {
		close(leases.changed)
		leases.changed = nil
	}
}

package shardvault

import (
	"context"
	"fmt"
)

const shardMappingConcurrentExtensions = 1

func (extensions *shardMappingExtensions) acquireSlot(ctx context.Context) error {
	extensions.lock.Lock()
	if extensions.slots == nil {
		extensions.slots = make(chan struct{}, shardMappingConcurrentExtensions)
	}
	slots := extensions.slots
	extensions.lock.Unlock()
	select {
	case slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("wait for shard mapping extension slot: %w", ctx.Err())
	}
}

func (extensions *shardMappingExtensions) releaseSlot() {
	<-extensions.slots
}

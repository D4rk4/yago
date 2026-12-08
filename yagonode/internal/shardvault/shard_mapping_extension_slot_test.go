package shardvault

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type slotWaitContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (ctx *slotWaitContext) Done() <-chan struct{} {
	ctx.once.Do(func() { close(ctx.waiting) })
	return ctx.Context.Done()
}

func startExtensionBehindHeldSlot(
	t *testing.T,
	e *engine,
	index int,
) (context.CancelFunc, chan error) {
	t.Helper()
	if err := e.mappingExtensions.acquireSlot(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	waiting := &slotWaitContext{Context: ctx, waiting: make(chan struct{})}
	result := make(chan error, 1)
	go func() { result <- e.extendShardMapping(waiting, index) }()
	select {
	case <-waiting.waiting:
	case err := <-result:
		cancel()
		e.mappingExtensions.releaseSlot()
		t.Fatalf("extension did not wait for the held slot: %v", err)
	case <-time.After(time.Second):
		cancel()
		e.mappingExtensions.releaseSlot()
		<-result
		t.Fatal("extension did not request a slot")
	}
	return cancel, result
}

func TestShardMappingExtensionWaitsForTheHeldSlot(t *testing.T) {
	e := openTestEngine(t)
	source := e.shards[1]
	cancel, result := startExtensionBehindHeldSlot(t, e, 1)
	defer cancel()
	if e.shards[1] != source {
		e.mappingExtensions.releaseSlot()
		t.Fatal("extension replaced the shard while the slot was held")
	}
	e.mappingExtensions.releaseSlot()
	if err := receiveOutcome(t, result); err != nil {
		t.Fatalf("extension after slot release: %v", err)
	}
	if e.shards[1] == source || int64(e.shards[1].MaxSize) != 8*shardMappingUnit {
		t.Fatal("extension did not run after the slot was released")
	}
}

func TestShardMappingExtensionCancelledWhileWaitingForSlot(t *testing.T) {
	e := openTestEngine(t)
	source := e.shards[1]
	e.mappingExtensions.lock.Lock()
	e.mappingExtensions.pending[1] = true
	e.mappingExtensions.lock.Unlock()
	cancel, result := startExtensionBehindHeldSlot(t, e, 1)
	cancel()
	err := receiveOutcome(t, result)
	e.mappingExtensions.releaseSlot()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled slot wait = %v", err)
	}
	if e.shards[1] != source || e.mappingExtensions.pending[1] {
		t.Fatal("cancelled slot wait changed the shard or kept the pending flag")
	}
	if err := e.extendShardMapping(t.Context(), 1); err != nil {
		t.Fatalf("extension after cancelled wait: %v", err)
	}
	if e.shards[1] == source {
		t.Fatal("cancelled slot wait leaked the slot")
	}
}

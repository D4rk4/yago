package crawlbroker

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/boltvault"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestCrawlBrokerCloseInterruptsLeaseSweepAndReopens(t *testing.T) {
	set := withClock(t)
	base := time.Unix(1_000, 0)
	set(base)
	path := filepath.Join(t.TempDir(), "crawl-state.db")
	storage, err := boltvault.Open(path, 0)
	if err != nil {
		t.Fatalf("open crawl state: %v", err)
	}
	defer func() { _ = storage.Close() }()
	queue, err := newDurableOrderQueue(storage, time.Minute)
	if err != nil {
		t.Fatalf("open crawl queue: %v", err)
	}
	leases := make([]string, maximumLeaseRequeueChunk+1)
	for index := range leases {
		leases[index] = leaseOne(t, queue, fmt.Sprintf("expired-%03d", index), "worker")
	}
	live := leaseOne(t, queue, "live", "worker")
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		record, _, err := queue.leases.Get(tx, vault.Key(live))
		if err != nil {
			return fmt.Errorf("read live lease: %w", err)
		}
		record.ExpiresAtUnixNano = base.Add(3 * time.Minute).UnixNano()
		return queue.leases.Put(tx, vault.Key(live), record)
	}); err != nil {
		t.Fatalf("extend live lease: %v", err)
	}
	liveBefore, found := leaseRecordFor(t, queue, live)
	if !found {
		t.Fatal("live lease missing before sweep")
	}
	set(base.Add(2 * time.Minute))
	interruptLeaseSweepAfterFirstChunk(t, queue)
	if pending := pendingCount(t, queue); pending != maximumLeaseRequeueChunk {
		t.Fatalf("pending after cancellation = %d, want %d", pending, maximumLeaseRequeueChunk)
	}
	remaining := 0
	for _, lease := range leases {
		if _, found := leaseRecordFor(t, queue, lease); found {
			remaining++
		}
	}
	if remaining != 1 {
		t.Fatalf("expired leases after cancellation = %d, want 1", remaining)
	}
	if err := storage.Close(); err != nil {
		t.Fatalf("close crawl state: %v", err)
	}
	storage, err = boltvault.Open(path, 0)
	if err != nil {
		t.Fatalf("reopen crawl state: %v", err)
	}
	broker, err := Open(Config{ListenAddr: "127.0.0.1:0", LeaseTTL: time.Minute}, storage, nil)
	if err != nil {
		t.Fatalf("reopen crawl broker: %v", err)
	}
	defer broker.Close()
	if pending := pendingCount(t, broker.Orders); pending != len(leases) {
		t.Fatalf("pending after reopen = %d, want %d", pending, len(leases))
	}
	for _, lease := range leases {
		if _, found := leaseRecordFor(t, broker.Orders, lease); found {
			t.Fatal("expired lease remained after reopen")
		}
	}
	assertLiveLeaseUnchanged(t, broker.Orders, live, liveBefore)
}

func assertLiveLeaseUnchanged(
	t *testing.T,
	queue *DurableOrderQueue,
	lease string,
	before leaseRecord,
) {
	t.Helper()
	after, found := leaseRecordFor(t, queue, lease)
	if !found || !reflect.DeepEqual(after, before) {
		t.Fatal("live lease changed during recovery")
	}
}

func interruptLeaseSweepAfterFirstChunk(t *testing.T, queue *DurableOrderQueue) {
	t.Helper()
	started := make(chan struct{})
	release := make(chan struct{})
	previous := afterLeaseRequeueChunk
	chunks := 0
	afterLeaseRequeueChunk = func() {
		chunks++
		if chunks == 1 {
			close(started)
			<-release
		}
	}
	defer func() { afterLeaseRequeueChunk = previous }()
	ctx, cancel := context.WithCancel(context.Background())
	tick := make(chan time.Time)
	broker := &CrawlBroker{cancel: cancel, sweepDone: startLeaseSweep(ctx, queue, tick)}
	tick <- time.Time{}
	<-started
	closed := make(chan struct{})
	go func() { broker.Close(); close(closed) }()
	<-ctx.Done()
	select {
	case <-closed:
		t.Fatal("broker closed while the sweep chunk was active")
	default:
	}
	close(release)
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("broker did not close after the sweep chunk returned")
	}
	if chunks != 1 {
		t.Fatalf("processed chunks after cancellation = %d, want 1", chunks)
	}
}

func TestCanceledLeaseChunkRollsBack(t *testing.T) {
	set := withClock(t)
	base := time.Unix(2_000, 0)
	set(base)
	path := filepath.Join(t.TempDir(), "crawl-state.db")
	storage, err := boltvault.Open(path, 0)
	if err != nil {
		t.Fatalf("open crawl state: %v", err)
	}
	defer func() { _ = storage.Close() }()
	queue, err := newDurableOrderQueue(storage, time.Minute)
	if err != nil {
		t.Fatalf("open crawl queue: %v", err)
	}
	first := leaseOne(t, queue, "first", "worker")
	second := leaseOne(t, queue, "second", "worker")
	ctx, cancel := context.WithCancel(t.Context())
	matches := 0
	_, err = queue.requeueLeaseChunk(
		ctx,
		[]vault.Key{vault.Key(first), vault.Key(second)},
		func(leaseRecord) bool {
			matches++
			if matches == 1 {
				cancel()
			}
			return true
		},
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled chunk error = %v", err)
	}
	if pending := pendingCount(t, queue); pending != 0 {
		t.Fatalf("pending after rolled back chunk = %d, want 0", pending)
	}
	for _, lease := range []string{first, second} {
		if _, found := leaseRecordFor(t, queue, lease); !found {
			t.Fatal("canceled chunk removed a lease")
		}
	}
	if err := storage.Close(); err != nil {
		t.Fatalf("close crawl state: %v", err)
	}
	storage, err = boltvault.Open(path, 0)
	if err != nil {
		t.Fatalf("reopen crawl state: %v", err)
	}
	queue, err = newDurableOrderQueue(storage, time.Minute)
	if err != nil {
		t.Fatalf("reopen crawl queue: %v", err)
	}
	if pending := pendingCount(t, queue); pending != 0 {
		t.Fatalf("pending after reopen = %d, want 0", pending)
	}
	for _, lease := range []string{first, second} {
		if _, found := leaseRecordFor(t, queue, lease); !found {
			t.Fatal("rolled back lease did not survive reopen")
		}
	}
	set(base.Add(2 * time.Minute))
	if err := queue.sweepExpired(t.Context()); err != nil {
		t.Fatalf("retry lease sweep: %v", err)
	}
	if pending := pendingCount(t, queue); pending != 2 {
		t.Fatalf("pending after retry = %d, want 2", pending)
	}
}

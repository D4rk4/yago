package shardvault

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestTransactionAdmissionPrecedesPendingMaintenance(t *testing.T) {
	e := openTestEngine(t)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	transaction := e.newShardTxn(ctx, false, false)
	defer transaction.release()
	blocker := e.shardLeases.sequence()
	if err := e.shardLeases.acquireShared(ctx, 0, blocker); err != nil {
		t.Fatal(err)
	}
	defer e.shardLeases.releaseShared(0)
	intent := e.shardLeases.intent(0)
	defer e.shardLeases.cancelIntent(0, intent)
	if err := transaction.leaseShard(0); err != nil {
		t.Fatalf("older transaction could not pass pending maintenance: %v", err)
	}
}

func TestCancelledMaintenanceIntentDoesNotBlockLaterLease(t *testing.T) {
	var leases shardLeaseSet
	intent := leases.intent(0)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := leases.acquireExclusive(ctx, 0, intent); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled maintenance error = %v", err)
	}
	sequence := leases.sequence()
	if !leases.tryShared(0, sequence) {
		t.Fatal("cancelled maintenance retained its intent")
	}
	leases.releaseShared(0)
	intent = leases.intent(0)
	if err := leases.acquireExclusive(t.Context(), 0, intent); err != nil {
		t.Fatalf("maintenance after cancellation: %v", err)
	}
	leases.releaseExclusive(0, intent)
}

func TestWritableShardWaitRejectsCompletedBatchDeadline(t *testing.T) {
	e := &engine{}
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	waiting := &shardMaintenanceWaitError{shard: 0, context: ctx}
	if err := e.waitForShard(t.Context(), waiting); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("completed batch deadline = %v", err)
	}
	waiting.context = t.Context()
	if err := e.waitForShard(t.Context(), waiting); err != nil {
		t.Fatalf("active batch wait: %v", err)
	}
}

func TestShardLeaseOrdersPendingMaintenance(t *testing.T) {
	var leases shardLeaseSet
	older := leases.sequence()
	if err := leases.acquireShared(t.Context(), 0, older); err != nil {
		t.Fatal(err)
	}
	intent := leases.intent(0)
	newer := leases.sequence()
	ctxOlder, cancelOlder := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancelOlder()
	if err := leases.acquireShared(ctxOlder, 0, older); err != nil {
		t.Fatalf("older transaction could not pass pending intent: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	if err := leases.acquireShared(ctx, 0, newer); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("newer transaction error = %v, want deadline", err)
	}
	acquired := make(chan error, 1)
	go func() { acquired <- leases.acquireExclusive(t.Context(), 0, intent) }()
	leases.releaseShared(0)
	leases.releaseShared(0)
	select {
	case err := <-acquired:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("maintenance did not acquire the drained shard")
	}
	ctxHeld, cancelHeld := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancelHeld()
	if err := leases.acquireShared(ctxHeld, 0, older); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("older transaction bypassed held exclusive lease: %v", err)
	}
	leases.releaseExclusive(0, intent)
	if err := leases.acquireShared(t.Context(), 0, newer); err != nil {
		t.Fatalf("newer transaction did not enter after release: %v", err)
	}
	leases.releaseShared(0)
}

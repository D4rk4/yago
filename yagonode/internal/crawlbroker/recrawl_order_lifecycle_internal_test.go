package crawlbroker

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func requireRecrawlDepth(t *testing.T, queue *DurableOrderQueue, want int) {
	t.Helper()
	pending, err := queue.PendingRecrawls(t.Context())
	if err != nil || pending != want {
		t.Fatalf("pending recrawls = %d, %v, want %d", pending, err, want)
	}
}

func TestRecrawlLeaseExpiryAndAcknowledgmentMaintainIndex(t *testing.T) {
	set := withClock(t)
	base := time.Unix(1000, 0)
	set(base)
	queue := memQueue(t)
	legacy := testOrder("legacy")
	legacy.Requests[0].URL = "https://example.test/legacy"
	publishOrders(t, queue, legacy, recrawlOrder("recrawl", true))
	requireRecrawlDepth(t, queue, 1)

	data, _, found, err := queue.leasePopForSession(t.Context(), "worker", "")
	if err != nil || !found {
		t.Fatalf("lease recrawl = %t, %v", found, err)
	}
	order, err := yagocrawlcontract.UnmarshalCrawlOrder(data)
	if err != nil || !order.Recrawl ||
		order.Priority != yagocrawlcontract.CrawlOrderPriorityAutomaticDiscovery {
		t.Fatalf("leased order = %+v, %v", order, err)
	}
	requireRecrawlDepth(t, queue, 0)
	set(base.Add(DefaultLeaseTTL))
	if err := queue.sweepExpired(t.Context()); err != nil {
		t.Fatalf("requeue expired recrawl: %v", err)
	}
	requireRecrawlDepth(t, queue, 1)
	data, leaseID, found, err := queue.leasePopForSession(t.Context(), "worker", "")
	if err != nil || !found {
		t.Fatalf("lease requeued recrawl = %t, %v", found, err)
	}
	order, err = yagocrawlcontract.UnmarshalCrawlOrder(data)
	if err != nil || !order.Recrawl {
		t.Fatalf("requeued order = %+v, %v", order, err)
	}
	if _, err := queue.ackLeaseWithTarget(t.Context(), leaseID); err != nil {
		t.Fatalf("acknowledge recrawl: %v", err)
	}
	requireRecrawlDepth(t, queue, 0)
	if got := leaseOrderName(t, queue); got != "legacy" {
		t.Fatalf("remaining lease = %q, want legacy", got)
	}
}

func TestClearPendingOrdersRemovesRecrawlIndex(t *testing.T) {
	queue := memQueue(t)
	legacy := testOrder("legacy")
	legacy.Requests[0].URL = "https://example.test/legacy"
	publishOrders(t, queue, legacy, recrawlOrder("recrawl", false))
	requireRecrawlDepth(t, queue, 1)
	removed, err := queue.ClearPendingOrders(t.Context())
	if err != nil || removed != 2 {
		t.Fatalf("clear pending = %d, %v", removed, err)
	}
	requireRecrawlDepth(t, queue, 0)
	if _, _, found, err := queue.leasePopForSession(
		t.Context(),
		"worker",
		"",
	); err != nil ||
		found {
		t.Fatalf("lease after clear = %t, %v", found, err)
	}
}

func TestRecrawlClearPreservesOrderWhenIndexDeletionFails(t *testing.T) {
	fixture := scriptedQueue(t)
	fixture.engine.transactional = true
	publishOrders(t, fixture.queue, recrawlOrder("pending", false))
	failure := errors.New("delete failed")
	fixture.engine.deleteErrors[recrawlOrderIndexBucket] = failure
	removed, err := fixture.queue.ClearPendingOrders(t.Context())
	if removed != 0 || !errors.Is(err, failure) {
		t.Fatalf("clear with failed index deletion = %d, %v", removed, err)
	}
	delete(fixture.engine.deleteErrors, recrawlOrderIndexBucket)
	requireRecrawlDepth(t, fixture.queue, 1)
	removed, err = fixture.queue.ClearPendingOrders(t.Context())
	if removed != 1 || err != nil {
		t.Fatalf("clear after storage recovery = %d, %v", removed, err)
	}
	requireRecrawlDepth(t, fixture.queue, 0)
}

func TestPendingRecrawlsRefusesCorruptLength(t *testing.T) {
	fixture := scriptedQueue(t)
	publishOrders(t, fixture.queue, recrawlOrder("pending", false))
	lengths := fixture.engine.buckets["__lengths__"]
	valid := append([]byte(nil), lengths[string(recrawlOrderIndexBucket)]...)
	lengths[string(recrawlOrderIndexBucket)] = []byte{1}
	if pending, err := fixture.queue.PendingRecrawls(t.Context()); err == nil || pending != 0 {
		t.Fatalf("read corrupt recrawl depth = %d, %v", pending, err)
	}
	lengths[string(recrawlOrderIndexBucket)] = valid
	requireRecrawlDepth(t, fixture.queue, 1)
}

func TestRecrawlPriorityPrunesStaleEntries(t *testing.T) {
	queue := memQueue(t)
	if err := queue.vault.Update(t.Context(), func(tx *vault.Txn) error {
		if err := queue.recrawlOrderIndex.Put(tx, orderKey(0), priorityIndexMarker); err != nil {
			return fmt.Errorf("store stale recrawl: %w", err)
		}

		return nil
	}); err != nil {
		t.Fatal(err)
	}
	requireRecrawlDepth(t, queue, 1)
	if _, _, found, err := queue.leasePopForSession(
		t.Context(),
		"worker",
		"",
	); err != nil ||
		found {
		t.Fatalf("lease stale entry = %t, %v", found, err)
	}
	requireRecrawlDepth(t, queue, 0)
}

package crawlbroker

import "testing"

func requireAutomaticDiscoveryDepth(t *testing.T, queue *DurableOrderQueue, want int) {
	t.Helper()
	pending, err := queue.PendingAutomaticDiscoveries(t.Context())
	if err != nil || pending != want {
		t.Fatalf("pending automatic discoveries = %d, %v, want %d", pending, err, want)
	}
}

func TestPendingAutomaticDiscoveriesCountsOnlyWaitingDiscoveryOrders(t *testing.T) {
	queue := memQueue(t)
	requireAutomaticDiscoveryDepth(t, queue, 0)
	publishOrders(t, queue, testOrder("operator"), recrawlOrder("refresh", true))
	requireAutomaticDiscoveryDepth(t, queue, 0)
	publishOrders(t, queue, automaticDiscoveryOrder("first"), automaticDiscoveryOrder("second"))
	requireAutomaticDiscoveryDepth(t, queue, 2)
	for range 4 {
		if _, _, found, err := queue.leasePopForSession(
			t.Context(), "worker", "",
		); err != nil || !found {
			t.Fatalf("lease = %t, %v", found, err)
		}
	}
	requireAutomaticDiscoveryDepth(t, queue, 0)
}

func TestPendingAutomaticDiscoveriesRefusesCorruptLength(t *testing.T) {
	fixture := scriptedQueue(t)
	publishOrders(t, fixture.queue, automaticDiscoveryOrder("pending"))
	fixture.engine.buckets["__lengths__"][string(automaticOrderIndexBucket)] = []byte{1}
	if pending, err := fixture.queue.PendingAutomaticDiscoveries(
		t.Context(),
	); err == nil || pending != 0 {
		t.Fatalf("read corrupt discovery depth = %d, %v", pending, err)
	}
}

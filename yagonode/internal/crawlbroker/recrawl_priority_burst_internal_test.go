package crawlbroker

import (
	"errors"
	"fmt"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func publishRecrawlOrders(t *testing.T, queue *DurableOrderQueue, first, last int) {
	t.Helper()
	for index := first; index <= last; index++ {
		publishOrders(t, queue, recrawlOrder(fmt.Sprintf("recrawl-%d", index), false))
	}
}

func requireLeaseSequence(t *testing.T, queue *DurableOrderQueue, want ...string) {
	t.Helper()
	for _, name := range want {
		if got := leaseOrderName(t, queue); got != name {
			t.Fatalf("leased %q, want %q in %v", got, name, want)
		}
	}
}

func TestRecrawlPriorityBurstServesWaitingNormalOrders(t *testing.T) {
	queue := memQueue(t)
	publishOrders(t, queue, testOrder("normal-1"), testOrder("normal-2"))
	publishRecrawlOrders(t, queue, 1, 7)

	requireLeaseSequence(t, queue,
		"recrawl-1", "recrawl-2", "recrawl-3", "normal-1",
		"recrawl-4", "recrawl-5", "recrawl-6", "normal-2",
		"recrawl-7",
	)
}

func TestRecrawlPriorityBurstKeepsAutomaticDiscoveryBurst(t *testing.T) {
	queue := memQueue(t)
	publishOrders(t, queue,
		testOrder("normal-1"),
		automaticOrder("automatic-1"), automaticOrder("automatic-2"),
		automaticOrder("automatic-3"), automaticOrder("automatic-4"),
	)
	publishRecrawlOrders(t, queue, 1, 4)

	requireLeaseSequence(t, queue,
		"recrawl-1", "recrawl-2", "recrawl-3", "automatic-1",
		"recrawl-4", "automatic-2", "automatic-3", "normal-1",
		"automatic-4",
	)
}

func TestRecrawlPriorityBurstLeasesRecrawlOnlyQueue(t *testing.T) {
	queue := memQueue(t)
	publishRecrawlOrders(t, queue, 1, 5)
	requireLeaseSequence(t, queue,
		"recrawl-1", "recrawl-2", "recrawl-3", "recrawl-4", "recrawl-5",
	)
	publishRecrawlOrders(t, queue, 6, 6)
	publishOrders(t, queue, testOrder("normal"))

	requireLeaseSequence(t, queue, "normal", "recrawl-6")
}

func TestRecrawlPriorityBurstSurvivesQueueReopen(t *testing.T) {
	engine := newScriptedEngine()
	firstVault, err := vault.New(engine)
	if err != nil {
		t.Fatalf("first vault: %v", err)
	}
	first, err := newDurableOrderQueue(firstVault, DefaultLeaseTTL)
	if err != nil {
		t.Fatalf("first queue: %v", err)
	}
	publishOrders(t, first, testOrder("normal"))
	publishRecrawlOrders(t, first, 1, 4)
	requireLeaseSequence(t, first, "recrawl-1", "recrawl-2")

	secondVault, err := vault.New(engine)
	if err != nil {
		t.Fatalf("second vault: %v", err)
	}
	second, err := newDurableOrderQueue(secondVault, DefaultLeaseTTL)
	if err != nil {
		t.Fatalf("second queue: %v", err)
	}
	requireLeaseSequence(t, second, "recrawl-3", "normal", "recrawl-4")
}

func TestRecrawlPriorityBurstRefusesUnreadableCounter(t *testing.T) {
	fixture := scriptedQueue(t)
	publishRecrawlOrders(t, fixture.queue, 1, 1)
	fixture.engine.buckets[seqBucket][string(recrawlPriorityBurstKey)] = []byte{1, 2, 3}
	if _, _, found, err := fixture.queue.leasePopForSession(
		t.Context(), "worker", testWorkerSessionID,
	); err == nil || found {
		t.Fatalf("lease with unreadable recrawl burst = %t, %v", found, err)
	}
}

func TestRecrawlPriorityBurstRefusesUnstorableCounter(t *testing.T) {
	fixture := scriptedQueue(t)
	publishRecrawlOrders(t, fixture.queue, 1, 1)
	failure := errors.New("burst put failed")
	fixture.engine.putKeyErrors[seqBucket] = map[string]error{
		string(recrawlPriorityBurstKey): failure,
	}
	if _, _, found, err := fixture.queue.leasePopForSession(
		t.Context(), "worker", testWorkerSessionID,
	); !errors.Is(err, failure) || found {
		t.Fatalf("lease with unstorable recrawl burst = %t, %v", found, err)
	}
	delete(fixture.engine.putKeyErrors, seqBucket)
	requireLeaseSequence(t, fixture.queue, "recrawl-1")
}

package crawlbroker

import (
	"errors"
	"fmt"
	"testing"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func requireOutstandingURLAdmission(
	t *testing.T,
	queue *DurableOrderQueue,
	order yagocrawlcontract.CrawlOrder,
	duplicate bool,
) {
	t.Helper()
	got, err := queue.PublishUnlessOutstanding(t.Context(), order.Requests[0].URL, order)
	if err != nil || got != duplicate {
		t.Fatalf("publish unless outstanding = %t, %v, want %t, nil", got, err, duplicate)
	}
}

func requireOutstandingURLRecord(
	t *testing.T,
	queue *DurableOrderQueue,
	target string,
	want bool,
) {
	t.Helper()
	if err := queue.vault.View(t.Context(), func(tx *vault.Txn) error {
		_, found, err := queue.activeDiscoveryKeys.Get(tx, vault.Key(target))
		if err != nil {
			return fmt.Errorf("read outstanding URL record: %w", err)
		}
		if found != want {
			t.Fatalf("outstanding URL record present = %t, want %t", found, want)
		}

		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPublishUnlessOutstandingAdmitsAgainOnlyAfterTheOrderEnds(t *testing.T) {
	priorities := map[string]yagocrawlcontract.CrawlOrderPriority{
		"ordinary":            yagocrawlcontract.CrawlOrderPriorityNormal,
		"automatic discovery": yagocrawlcontract.CrawlOrderPriorityAutomaticDiscovery,
	}
	for name, priority := range priorities {
		t.Run(name, func(t *testing.T) {
			queue := memQueue(t)
			order := testOrder("recrawl")
			order.Priority = priority
			other := testOrder("other")
			other.Priority = priority
			requireOutstandingURLAdmission(t, queue, order, false)
			requireOutstandingURLAdmission(t, queue, order, true)
			requireOutstandingURLAdmission(t, queue, other, false)
			if cleared, err := queue.ClearPendingOrders(t.Context()); err != nil || cleared != 2 {
				t.Fatalf("clear pending = %d, %v", cleared, err)
			}
			requireOutstandingURLRecord(t, queue, order.Requests[0].URL, false)
			requireOutstandingURLAdmission(t, queue, order, false)

			_, _, found, err := queue.leasePopForSession(t.Context(), "worker", "session")
			if err != nil || !found {
				t.Fatalf("lease = %t, %v", found, err)
			}
			requireOutstandingURLAdmission(t, queue, order, true)
			if err := queue.requeueLeasesMatching(
				t.Context(),
				func(leaseRecord) bool { return true },
			); err != nil {
				t.Fatalf("requeue: %v", err)
			}
			requireOutstandingURLAdmission(t, queue, order, true)

			_, leaseID, found, err := queue.leasePopForSession(t.Context(), "worker", "session")
			if err != nil || !found {
				t.Fatalf("lease requeued = %t, %v", found, err)
			}
			if _, err := queue.ackLeaseWithOwner(
				t.Context(),
				leaseID,
				"worker",
				"session",
			); err != nil {
				t.Fatalf("ack: %v", err)
			}
			requireOutstandingURLRecord(t, queue, order.Requests[0].URL, false)
			requireOutstandingURLAdmission(t, queue, order, false)
		})
	}
}

func TestKeyedOrdinaryPublicationKeepsPermanentIdempotency(t *testing.T) {
	queue := memQueue(t)
	order := testOrder("operator")
	key := order.Requests[0].URL
	for _, duplicate := range []bool{false, true} {
		got, err := queue.PublishOnce(t.Context(), key, order)
		if err != nil || got != duplicate {
			t.Fatalf("publish once = %t, %v, want %t, nil", got, err, duplicate)
		}
	}
	if cleared, err := queue.ClearPendingOrders(t.Context()); err != nil || cleared != 1 {
		t.Fatalf("clear pending = %d, %v", cleared, err)
	}
	if got, err := queue.PublishOnce(t.Context(), key, order); err != nil || !got {
		t.Fatalf("publish once after clearing = %t, %v, want true, nil", got, err)
	}
}

func requireOutstandingURLRefusal(t *testing.T, queue *DurableOrderQueue) {
	t.Helper()
	order := testOrder("refused")
	outstanding, err := queue.PublishUnlessOutstanding(t.Context(), order.Requests[0].URL, order)
	if err == nil || outstanding {
		t.Fatalf("refused publication = %t, %v, want false and an error", outstanding, err)
	}
}

func TestPublishUnlessOutstandingRefusesAnOrderItCannotStore(t *testing.T) {
	t.Run("encoding failure", func(t *testing.T) {
		restore := marshalCrawlOrder
		t.Cleanup(func() { marshalCrawlOrder = restore })
		marshalCrawlOrder = func(yagocrawlcontract.CrawlOrder) ([]byte, error) {
			return nil, errors.New("encoding failed")
		}
		requireOutstandingURLRefusal(t, memQueue(t))
	})
	t.Run("storage pressure", func(t *testing.T) {
		queue := memQueue(t)
		queue.growthAdmission = &scriptedGrowthAdmission{err: errors.New("pressure")}
		requireOutstandingURLRefusal(t, queue)
		if depth, err := queue.Depth(t.Context()); err != nil || depth != (QueueDepth{}) {
			t.Fatalf("depth under storage pressure = %+v, %v, want empty", depth, err)
		}
	})
	t.Run("storage accepts growth", func(t *testing.T) {
		queue := memQueue(t)
		admission := &scriptedGrowthAdmission{}
		queue.growthAdmission = admission
		requireOutstandingURLAdmission(t, queue, testOrder("admitted"), false)
		if admission.calls != 1 {
			t.Fatalf("growth checks = %d, want 1", admission.calls)
		}
	})
	t.Run("transaction failure", func(t *testing.T) {
		queue, engine := automaticDiscoveryTransactionQueue(t)
		engine.updateFailureAfter = 1
		requireOutstandingURLRefusal(t, queue)
	})
}

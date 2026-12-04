package crawlbroker

import (
	"fmt"
	"testing"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func recrawlOrder(name string, automatic bool) yagocrawlcontract.CrawlOrder {
	order := testOrder(name)
	order.Requests[0].URL = "https://example.test/" + name
	order.Recrawl = true
	if automatic {
		order.Priority = yagocrawlcontract.CrawlOrderPriorityAutomaticDiscovery
	}

	return order
}

func TestRecrawlOrdersLeadLegacyOrdersWithoutChangingBurst(t *testing.T) {
	queue := memQueue(t)
	for index := range 12 {
		normal := testOrder(fmt.Sprintf("normal-%d", index))
		normal.Requests[0].URL = "https://example.test/normal"
		automatic := automaticOrder(fmt.Sprintf("automatic-%d", index))
		automatic.Requests[0].URL = "https://example.test/automatic"
		publishOrders(t, queue, normal, automatic)
	}
	if got := leaseOrderName(t, queue); got != "automatic-0" {
		t.Fatalf("first lease = %q", got)
	}
	publishOrders(
		t,
		queue,
		recrawlOrder("recrawl-normal", false),
		recrawlOrder("recrawl-automatic", true),
	)

	for _, want := range []string{
		"recrawl-normal", "recrawl-automatic", "automatic-1", "automatic-2", "normal-0",
	} {
		if got := leaseOrderName(t, queue); got != want {
			t.Fatalf("lease = %q, want %q", got, want)
		}
	}
}

func TestRecrawlOrdersLeadGlobalFIFOWhenAutomaticPriorityIsDisabled(t *testing.T) {
	queue := memQueue(t)
	queue.SetAutomaticDiscoveryPriority(false)
	normal := testOrder("normal")
	normal.Requests[0].URL = "https://example.test/normal"
	automatic := automaticOrder("automatic")
	automatic.Requests[0].URL = "https://example.test/automatic"
	publishOrders(t, queue, normal, automatic, recrawlOrder("recrawl", true))

	for _, want := range []string{"recrawl", "normal", "automatic"} {
		if got := leaseOrderName(t, queue); got != want {
			t.Fatalf("lease = %q, want %q", got, want)
		}
	}
}

func TestUntrackedAutomaticDiscoveryIgnoresManualRecrawls(t *testing.T) {
	queue := memQueue(t)
	manual := recrawlOrder("same", false)
	automatic := recrawlOrder("same", true)
	publishOrders(t, queue, manual)
	data, err := yagocrawlcontract.MarshalCrawlOrder(automatic)
	if err != nil {
		t.Fatal(err)
	}
	duplicate, err := queue.completeAutomaticDiscoveryIntent(
		t.Context(),
		manual.Requests[0].URL,
		data,
		true,
	)
	if err != nil || duplicate {
		t.Fatalf("recover automatic recrawl = duplicate %t, %v", duplicate, err)
	}
	requireRecrawlDepth(t, queue, 2)
}

func TestUntrackedAutomaticDiscoveryFindsAutomaticRecrawls(t *testing.T) {
	queue := memQueue(t)
	order := recrawlOrder("same", true)
	publishOrders(t, queue, order)
	data, err := yagocrawlcontract.MarshalCrawlOrder(order)
	if err != nil {
		t.Fatal(err)
	}
	duplicate, err := queue.completeAutomaticDiscoveryIntent(
		t.Context(),
		order.Requests[0].URL,
		data,
		true,
	)
	if err != nil || !duplicate {
		t.Fatalf("recover automatic recrawl = duplicate %t, %v", duplicate, err)
	}
	requireRecrawlDepth(t, queue, 1)
}

func TestUntrackedAutomaticDiscoveryRejectsMalformedRecrawls(t *testing.T) {
	queue := memQueue(t)
	if err := queue.vault.Update(t.Context(), func(tx *vault.Txn) error {
		if err := queue.orders.Put(tx, orderKey(0), []byte("{")); err != nil {
			return fmt.Errorf("store malformed order: %w", err)
		}
		if err := queue.recrawlOrderIndex.Put(tx, orderKey(0), priorityIndexMarker); err != nil {
			return fmt.Errorf("store recrawl index: %w", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	order := recrawlOrder("same", true)
	data, err := yagocrawlcontract.MarshalCrawlOrder(order)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := queue.completeAutomaticDiscoveryIntent(
		t.Context(),
		order.Requests[0].URL,
		data,
		true,
	); err == nil {
		t.Fatal("malformed recrawl was accepted")
	}
	requireRecrawlDepth(t, queue, 1)
}

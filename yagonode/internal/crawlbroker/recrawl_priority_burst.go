package crawlbroker

import (
	"fmt"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const recrawlPriorityBurst uint64 = 3

var recrawlPriorityBurstKey = vault.Key("recrawlPriorityBurst")

type recrawlBurstUpdate struct {
	current uint64
	next    uint64
}

func (q *DurableOrderQueue) recrawlPriorityBurstTx(tx *vault.Txn) (uint64, error) {
	burst, _, err := q.seq.Get(tx, recrawlPriorityBurstKey)
	if err != nil {
		return 0, fmt.Errorf("read recrawl crawl burst: %w", err)
	}

	return burst, nil
}

func (q *DurableOrderQueue) recrawlBurstAfterLease(
	burst uint64,
	leased pendingOrderHead,
) recrawlBurstUpdate {
	next := uint64(0)
	if leased.index == q.recrawlOrderIndex {
		next = min(burst+1, recrawlPriorityBurst)
	}

	return recrawlBurstUpdate{current: burst, next: next}
}

func (q *DurableOrderQueue) storeRecrawlPriorityBurstTx(
	tx *vault.Txn,
	update recrawlBurstUpdate,
) error {
	if update.next == update.current {
		return nil
	}
	if err := q.seq.Put(tx, recrawlPriorityBurstKey, update.next); err != nil {
		return fmt.Errorf("store recrawl crawl burst: %w", err)
	}

	return nil
}

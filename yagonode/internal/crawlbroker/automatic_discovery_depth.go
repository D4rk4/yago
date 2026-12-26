package crawlbroker

import (
	"context"
	"fmt"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func (q *DurableOrderQueue) PendingAutomaticDiscoveries(ctx context.Context) (int, error) {
	pending, err := q.waitingOrders(ctx, q.automaticOrderIndex)
	if err != nil {
		return 0, fmt.Errorf("read pending automatic discovery orders: %w", err)
	}

	return pending, nil
}

func (q *DurableOrderQueue) waitingOrders(
	ctx context.Context,
	orders *vault.Collection[[]byte],
) (int, error) {
	var waiting int
	if err := q.vault.View(ctx, func(tx *vault.Txn) error {
		var err error
		if waiting, err = orders.Len(tx); err != nil {
			return fmt.Errorf("read order index length: %w", err)
		}

		return nil
	}); err != nil {
		return 0, fmt.Errorf("view waiting orders: %w", err)
	}

	return waiting, nil
}

package crawlbroker

import (
	"context"
	"fmt"
)

func (q *DurableOrderQueue) PendingRecrawls(ctx context.Context) (int, error) {
	pending, err := q.waitingOrders(ctx, q.recrawlOrderIndex)
	if err != nil {
		return 0, fmt.Errorf("read pending recrawl orders: %w", err)
	}

	return pending, nil
}

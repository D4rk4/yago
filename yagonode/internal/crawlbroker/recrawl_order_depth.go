package crawlbroker

import (
	"context"
	"fmt"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func (q *DurableOrderQueue) PendingRecrawls(ctx context.Context) (int, error) {
	var pending int
	err := q.vault.View(ctx, func(tx *vault.Txn) error {
		var err error
		pending, err = q.recrawlOrderIndex.Len(tx)
		if err != nil {
			return fmt.Errorf("read recrawl index length: %w", err)
		}

		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("read pending recrawl orders: %w", err)
	}

	return pending, nil
}

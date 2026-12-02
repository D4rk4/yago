package yagonode

import (
	"context"
	"fmt"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/crawlbroker"
)

type outstandingRecrawlOrderQueue struct {
	orders *crawlbroker.DurableOrderQueue
}

func (q outstandingRecrawlOrderQueue) PublishOnce(
	ctx context.Context,
	target string,
	order yagocrawlcontract.CrawlOrder,
) (bool, error) {
	outstanding, err := q.orders.PublishUnlessOutstanding(ctx, target, order)
	if err != nil {
		return false, fmt.Errorf("publish recrawl order: %w", err)
	}

	return outstanding, nil
}

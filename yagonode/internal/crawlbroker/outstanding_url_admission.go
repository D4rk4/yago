package crawlbroker

import (
	"context"
	"fmt"

	"github.com/D4rk4/yago/yagocrawlcontract"
)

func (q *DurableOrderQueue) PublishUnlessOutstanding(
	ctx context.Context,
	target string,
	order yagocrawlcontract.CrawlOrder,
) (bool, error) {
	data, err := marshalCrawlOrder(order)
	if err != nil {
		return false, fmt.Errorf("encode crawl order: %w", err)
	}
	q.discoveryAdmission.Lock()
	defer q.discoveryAdmission.Unlock()
	if q.growthAdmission != nil {
		if err := q.growthAdmission.CheckGrowth(); err != nil {
			return false, fmt.Errorf("crawl order growth admission: %w", err)
		}
	}
	duplicate, err := q.completeAutomaticDiscoveryIntent(ctx, target, data, false)
	if err != nil {
		return false, fmt.Errorf("enqueue crawl order: %w", err)
	}
	if !duplicate {
		q.signal()
	}

	return duplicate, nil
}

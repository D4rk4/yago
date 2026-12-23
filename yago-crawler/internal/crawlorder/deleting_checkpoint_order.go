package crawlorder

import (
	"context"
	"log/slog"

	"github.com/D4rk4/yago/yagocrawlcontract"
)

const msgOrderReturnedDuringCheckpointDeletion = "crawl order returned during checkpoint deletion"

func (c *CrawlOrderConsumer) returnOrderDuringCheckpointDeletion(
	ctx context.Context,
	order yagocrawlcontract.CrawlOrder,
	delivery CrawlOrderDelivery,
) {
	slog.WarnContext(ctx,
		msgOrderReturnedDuringCheckpointDeletion,
		slog.String("handle", order.Profile.Handle),
	)
	c.requeueOrder(ctx, order, delivery)
}

package crawlorder

import (
	"context"
	"log/slog"
	"time"

	"github.com/D4rk4/yago/yago-crawler/internal/crawllease"
)

const msgOrderHandoffExpired = "crawl order handoff expired"

func handOffCrawlOrder(
	ctx context.Context,
	out chan<- CrawlOrderDelivery,
	delivery CrawlOrderDelivery,
	leaseGrants *crawllease.GrantRegistry,
) bool {
	var handoffWindow time.Duration
	if leaseGrants != nil {
		handoffWindow = leaseGrants.LeaseTimeToLive()
	}
	var expired <-chan time.Time
	if handoffWindow > 0 {
		timer := time.NewTimer(handoffWindow)
		defer timer.Stop()
		expired = timer.C
	}
	select {
	case out <- delivery:
		return true
	case <-ctx.Done():
		return false
	case <-expired:
		slog.WarnContext(ctx, msgOrderHandoffExpired, slog.String("leaseId", delivery.LeaseID))

		return false
	}
}

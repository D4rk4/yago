package crawlbroker

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

const msgCrawlOrderDeliveryConfirmationExpired = "crawl order delivery confirmation expired"

var errCrawlOrderDeliveryConfirmationExpired = errors.New(
	msgCrawlOrderDeliveryConfirmationExpired,
)

func (r *workerSessionRegistry) deliveryConfirmationWindow() time.Duration {
	return r.retention
}

func (c *crawlOrderDeliveryConfirmation) waitWithin(
	ctx context.Context,
	confirmationWindow time.Duration,
) error {
	windowContext, cancel := context.WithTimeoutCause(
		ctx,
		confirmationWindow,
		errCrawlOrderDeliveryConfirmationExpired,
	)
	defer cancel()
	err := c.wait(windowContext)
	if errors.Is(err, errCrawlOrderDeliveryConfirmationExpired) {
		slog.WarnContext(
			ctx,
			msgCrawlOrderDeliveryConfirmationExpired,
			slog.Int("leases", len(c.expectedLeaseIDs)),
			slog.Duration("window", confirmationWindow),
		)
	}

	return err
}

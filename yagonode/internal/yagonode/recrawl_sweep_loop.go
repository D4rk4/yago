package yagonode

import (
	"context"
	"log/slog"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/recrawlfrontier"
)

const (
	defaultRecrawlSweepInterval   = time.Minute
	defaultRecrawlSweepBatch      = 256
	msgRecrawlSweepClaimFailed    = "recrawl sweep claim failed"
	msgRecrawlSweepDepthFailed    = "recrawl sweep depth failed"
	msgRecrawlSweepProfileMissing = "recrawl sweep skipped url with unknown profile"
	msgRecrawlSweepPublishFailed  = "recrawl sweep publish failed"
	msgRecrawlSwept               = "recrawl sweep re-dispatched due urls"
)

type recrawlBacklog interface {
	PendingRecrawls(context.Context) (int, error)
}

type recrawlPublisher interface {
	PublishOnce(
		ctx context.Context,
		target string,
		order yagocrawlcontract.CrawlOrder,
	) (bool, error)
}

// recrawlSweeper drains the recrawl schedule: each pass claims the URLs that have
// come due and re-dispatches each as a fresh single-URL crawl order under its
// recorded profile.
type recrawlSweeper struct {
	frontier               *recrawlfrontier.Frontier
	publisher              recrawlPublisher
	backlog                recrawlBacklog
	initiator              yagomodel.Hash
	mint                   func() []byte
	now                    func() time.Time
	batch                  int
	conditional            conditionalRecrawl
	conditionalFetchIssues conditionalFetchIssueObserver
}

var newRecrawlSweepTicks = func(interval time.Duration) (<-chan time.Time, func()) {
	ticker := time.NewTicker(interval)

	return ticker.C, ticker.Stop
}

func runRecrawlSweepLoop(ctx context.Context, sweeper recrawlSweeper) {
	sweeper.sweepOnce(ctx)

	ticks, stop := newRecrawlSweepTicks(defaultRecrawlSweepInterval)
	defer stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks:
			sweeper.sweepOnce(ctx)
		}
	}
}

func (s recrawlSweeper) sweepOnce(ctx context.Context) {
	pending, err := s.backlog.PendingRecrawls(ctx)
	if err != nil {
		slog.ErrorContext(ctx, msgRecrawlSweepDepthFailed, slog.Any("error", err))

		return
	}
	capacity := s.batch - pending
	if capacity <= 0 {
		return
	}
	now := s.now()
	due, err := s.frontier.ClaimDue(ctx, now, capacity)
	if err != nil {
		slog.ErrorContext(ctx, msgRecrawlSweepClaimFailed, slog.Any("error", err))

		return
	}
	dispatched := 0
	for _, item := range due {
		if s.redispatch(ctx, item, now) {
			dispatched++
		}
	}
	if dispatched > 0 {
		slog.DebugContext(ctx, msgRecrawlSwept, slog.Int("urls", dispatched))
	}
}

func (s recrawlSweeper) redispatch(
	ctx context.Context,
	item recrawlfrontier.DueURL,
	now time.Time,
) bool {
	profile, priority, found, err := s.frontier.DispatchByHandle(ctx, item.ProfileHandle)
	if err != nil {
		slog.ErrorContext(ctx, msgRecrawlSweepClaimFailed,
			slog.String("url", item.URL), slog.Any("error", err))

		return false
	}
	if !found {
		slog.WarnContext(ctx, msgRecrawlSweepProfileMissing,
			slog.String("url", item.URL), slog.String("profile", item.ProfileHandle))

		return false
	}
	conditionalFetch := s.conditional.issuedConditionalFetch(ctx, item.URL)
	order := yagocrawlcontract.CrawlOrder{
		Provenance: s.mint(),
		Priority:   priority,
		Profile:    profile,
		Recrawl:    true,
		Requests: []yagocrawlcontract.CrawlRequest{{
			URL:              item.URL,
			Mode:             yagocrawlcontract.CrawlRequestModeURL,
			ProfileHandle:    item.ProfileHandle,
			Initiator:        s.initiator,
			AppDate:          now,
			ConditionalFetch: conditionalFetch,
		}},
	}
	outstanding, err := s.publisher.PublishOnce(ctx, item.URL, order)
	if err != nil {
		slog.ErrorContext(ctx, msgRecrawlSweepPublishFailed,
			slog.String("url", item.URL), slog.Any("error", err))

		return false
	}
	if outstanding {
		return false
	}
	s.observePublishedConditionalFetch(conditionalFetch)

	return true
}

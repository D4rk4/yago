package crawlorder

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/D4rk4/yago/yago-crawler/internal/boundedqueue"
	"github.com/D4rk4/yago/yago-crawler/internal/frontier"
	"github.com/D4rk4/yago/yago-crawler/internal/frontiercheckpoint"
	"github.com/D4rk4/yago/yagocrawlcontract"
)

type interruptedAfterDeletionMark struct {
	context.Context
	checks int
}

func (interrupted *interruptedAfterDeletionMark) Err() error {
	interrupted.checks++
	if interrupted.checks == 1 {
		return nil
	}

	return context.Canceled
}

type deletingRunConsumer struct {
	consumer   *CrawlOrderConsumer
	frontier   *frontier.Frontier
	checkpoint *frontiercheckpoint.FrontierCheckpoint
	order      yagocrawlcontract.CrawlOrder
	identity   []byte
	shutdowns  int
	logged     bytes.Buffer
}

func newDeletingRunConsumer(t *testing.T) *deletingRunConsumer {
	t.Helper()
	checkpoint, err := frontiercheckpoint.Open(filepath.Join(t.TempDir(), "frontier-v1.db"))
	if err != nil {
		t.Fatalf("open checkpoint: %v", err)
	}
	t.Cleanup(func() { _ = checkpoint.Close() })
	order := identityTestOrder()
	identity, err := crawlOrderIdentity(order)
	if err != nil {
		t.Fatalf("identify order: %v", err)
	}
	if err := checkpoint.Begin(
		t.Context(),
		order.Provenance,
		identity,
		order.Priority,
	); err != nil {
		t.Fatalf("begin run: %v", err)
	}
	err = checkpoint.Delete(&interruptedAfterDeletionMark{Context: t.Context()}, order.Provenance)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted deletion = %v, want %v", err, context.Canceled)
	}
	fixture := &deletingRunConsumer{checkpoint: checkpoint, order: order, identity: identity}
	fixture.frontier = frontier.NewFrontier(
		1,
		nil,
		frontier.WithCheckpoint(checkpoint),
		frontier.WithCheckpointFailureShutdown(func() { fixture.shutdowns++ }),
	)
	fixture.consumer = NewCrawlOrderConsumer(
		boundedqueue.NewBoundedQueue[CrawlOrderDelivery](1),
		fixture.frontier,
	)
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&fixture.logged, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	return fixture
}

func (fixture *deletingRunConsumer) requireNothingDispatched(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if job, ok := fixture.frontier.Take(ctx); ok {
		t.Fatalf("returned order dispatched %q", job.URL)
	}
}

func (fixture *deletingRunConsumer) holdSettlingLease(t *testing.T, delivery CrawlOrderDelivery) {
	t.Helper()
	claim := fixture.consumer.active.claim(fixture.order.Provenance, delivery)
	if claim != activeOrderStartsRun {
		t.Fatalf("claim = %d, want start", claim)
	}
}

func (fixture *deletingRunConsumer) requireQuietReturn(t *testing.T) {
	t.Helper()
	if failure := fixture.frontier.CheckpointFailure(); failure != nil {
		t.Fatalf("checkpoint failure = %v, want none", failure)
	}
	if fixture.shutdowns != 0 {
		t.Fatalf("shutdowns = %d, want 0", fixture.shutdowns)
	}
	logged := fixture.logged.String()
	if strings.Count(logged, `msg="crawl order returned during checkpoint deletion"`) != 1 ||
		strings.Contains(logged, msgOrderCheckpointFailed) {
		t.Fatalf("log = %q", logged)
	}
	if reserved := fixture.consumer.active.provenances(); len(reserved) != 0 {
		t.Fatalf("reserved runs = %q, want none", reserved)
	}
}

func TestDeliveryDuringCheckpointDeletionReturnsOrderWithoutCheckpointFailure(t *testing.T) {
	for _, scenario := range []struct {
		name            string
		refusal         error
		settlingLeaseID string
	}{
		{name: "return accepted"},
		{name: "return refused", refusal: errors.New("lease disposition is no longer available")},
		{name: "earlier lease still settling", settlingLeaseID: "settling-lease"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			fixture := newDeletingRunConsumer(t)
			returned := 0
			delivery := CrawlOrderDelivery{
				LeaseID: "redelivered-lease",
				Order:   fixture.order,
				Nak: func(context.Context) error {
					returned++

					return scenario.refusal
				},
			}
			if scenario.settlingLeaseID != "" {
				settling := delivery
				settling.LeaseID = scenario.settlingLeaseID
				fixture.holdSettlingLease(t, settling)
			}

			fixture.consumer.accept(t.Context(), delivery)

			if returned != 1 {
				t.Fatalf("returns = %d, want 1", returned)
			}
			fixture.requireQuietReturn(t)
			fixture.requireNothingDispatched(t)
		})
	}
}

func TestDeliveryAfterCheckpointDeletionStartsFreshRunAndCompletes(t *testing.T) {
	fixture := newDeletingRunConsumer(t)
	fixture.consumer.accept(t.Context(), CrawlOrderDelivery{
		LeaseID: "early-lease",
		Order:   fixture.order,
		Nak:     func(context.Context) error { return nil },
	})
	if err := fixture.checkpoint.Delete(t.Context(), fixture.order.Provenance); err != nil {
		t.Fatalf("finish deletion: %v", err)
	}
	acknowledged := 0

	fixture.consumer.accept(t.Context(), CrawlOrderDelivery{
		LeaseID: "later-lease",
		Order:   fixture.order,
		Ack: func(context.Context) error {
			acknowledged++

			return nil
		},
		Nak: func(context.Context) error {
			t.Error("fresh run was returned")

			return nil
		},
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	job, ok := fixture.frontier.Take(ctx)
	if !ok || job.URL != fixture.order.Requests[0].URL {
		t.Fatalf("fresh run job = %q, %v", job.URL, ok)
	}
	fixture.frontier.Done(job, yagocrawlcontract.CrawlRunTally{})
	fixture.consumer.WaitForSettlements()

	if acknowledged != 1 || fixture.shutdowns != 0 {
		t.Fatalf("acks = %d, shutdowns = %d, want 1, 0", acknowledged, fixture.shutdowns)
	}
	status, err := fixture.checkpoint.Status(
		t.Context(),
		fixture.order.Provenance,
		fixture.identity,
	)
	if err != nil || status != frontiercheckpoint.RunMissing {
		t.Fatalf("checkpoint status = %v, %v, want missing", status, err)
	}
}

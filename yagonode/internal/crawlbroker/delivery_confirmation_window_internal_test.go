package crawlbroker

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/D4rk4/yago/yagonode/internal/crawlresults"
)

const shortDeliveryConfirmationWindow = 20 * time.Millisecond

func TestDeliveryConfirmationWindowSeparatesConfirmationSilenceAndCancellation(t *testing.T) {
	credit := newWorkerSessionDeliveryCredit()
	confirmed, err := credit.expect([]string{"confirmed"})
	if err != nil {
		t.Fatalf("expect confirmed delivery: %v", err)
	}
	credit.confirmExact([]string{"confirmed"})
	if err := confirmed.waitWithin(t.Context(), shortDeliveryConfirmationWindow); err != nil {
		t.Fatalf("confirmed delivery wait error = %v", err)
	}

	silent, err := credit.expect([]string{"silent"})
	if err != nil {
		t.Fatalf("expect silent delivery: %v", err)
	}
	started := time.Now()
	err = silent.waitWithin(t.Context(), shortDeliveryConfirmationWindow)
	if !errors.Is(err, errCrawlOrderDeliveryConfirmationExpired) {
		t.Fatalf("silent delivery wait error = %v", err)
	}
	if elapsed := time.Since(started); elapsed < shortDeliveryConfirmationWindow {
		t.Fatalf("silent delivery expired after %v, before the window", elapsed)
	}

	canceledCredit := newWorkerSessionDeliveryCredit()
	canceled, err := canceledCredit.expect([]string{"canceled"})
	if err != nil {
		t.Fatalf("expect canceled delivery: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err = canceled.waitWithin(ctx, time.Minute)
	if !errors.Is(err, context.Canceled) ||
		errors.Is(err, errCrawlOrderDeliveryConfirmationExpired) {
		t.Fatalf("canceled delivery wait error = %v", err)
	}
}

func TestUnconfirmedRecoveredBatchEndsTheOrderStream(t *testing.T) {
	server := newExchangeServer(memQueue(t), make(chan crawlresults.IngestDelivery))
	server.sessions.retention = shortDeliveryConfirmationWindow
	generation, err := server.sessions.activate(
		"worker",
		"session",
		func() {},
		func() error { return nil },
	)
	if err != nil {
		t.Fatalf("activate recovered delivery session: %v", err)
	}
	stream := &fakeOrderStream{ctx: t.Context()}
	err = server.streamRecoveredOrders(
		stream,
		"worker",
		"session",
		generation,
		[]leasedCrawlOrder{
			{LeaseID: "lease-a", OrderData: []byte("a")},
			{LeaseID: "lease-b", OrderData: []byte("b")},
		},
	)
	if status.Code(err) != codes.Aborted || len(stream.sent) != 1 {
		t.Fatalf("unconfirmed recovered batch result = %v, frames = %d", err, len(stream.sent))
	}
}

func TestUnconfirmedOrdinaryOrderEndsTheOrderStream(t *testing.T) {
	queue := memQueue(t)
	server := newExchangeServer(queue, make(chan crawlresults.IngestDelivery))
	server.sessions.retention = shortDeliveryConfirmationWindow
	for _, name := range []string{"unconfirmed", "withheld"} {
		if err := queue.Publish(t.Context(), testOrder(name)); err != nil {
			t.Fatalf("publish %s: %v", name, err)
		}
	}
	generation, err := server.sessions.activate(
		"worker",
		"session",
		func() {},
		func() error { return nil },
	)
	if err != nil {
		t.Fatalf("activate ordinary delivery session: %v", err)
	}
	stream := &fakeOrderStream{ctx: t.Context()}
	err = server.streamNewOrders(t.Context(), stream, "worker", "session", generation)
	if status.Code(err) != codes.Aborted || len(stream.sent) != 1 {
		t.Fatalf("unconfirmed ordinary order result = %v, frames = %d", err, len(stream.sent))
	}
	if pendingCount(t, queue) != 1 {
		t.Fatal("unconfirmed delivery leased the withheld order")
	}
}

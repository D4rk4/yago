package crawlorder

import (
	"context"
	"io"
	"reflect"
	"sync"
	"testing"
	"time"

	grpc "google.golang.org/grpc"

	"github.com/D4rk4/yago/yago-crawler/internal/crawllease"
	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagocrawlcontract/crawlrpc"
)

func TestCrawlOrderHandoffDeliversToReadyConsumer(t *testing.T) {
	registry := crawllease.NewGrantRegistry(t.Context(), 1)
	registry.Renew(time.Now(), time.Minute, nil, nil)
	out := make(chan CrawlOrderDelivery, 1)
	if !handOffCrawlOrder(t.Context(), out, CrawlOrderDelivery{LeaseID: "lease-ready"}, registry) {
		t.Fatal("handoff to a ready consumer failed")
	}
	if delivery := <-out; delivery.LeaseID != "lease-ready" {
		t.Fatalf("delivered lease = %q", delivery.LeaseID)
	}
}

func TestCrawlOrderHandoffEndsAfterLeaseTimeToLive(t *testing.T) {
	registry := crawllease.NewGrantRegistry(t.Context(), 1)
	registry.Renew(time.Now(), 20*time.Millisecond, nil, nil)
	finished := make(chan bool, 1)
	go func() {
		finished <- handOffCrawlOrder(
			t.Context(),
			make(chan CrawlOrderDelivery),
			CrawlOrderDelivery{LeaseID: "lease-blocked"},
			registry,
		)
	}()
	select {
	case delivered := <-finished:
		if delivered {
			t.Fatal("blocked handoff reported delivery")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked handoff outlived the lease time-to-live")
	}
}

func TestCrawlOrderHandoffWithoutLeaseTimeToLiveWaitsForCancellation(t *testing.T) {
	for name, registry := range map[string]*crawllease.GrantRegistry{
		"no registry":             nil,
		"no learned time-to-live": crawllease.NewGrantRegistry(t.Context(), 1),
	} {
		t.Run(name, func(t *testing.T) {
			const wait = 50 * time.Millisecond
			ctx, cancel := context.WithTimeout(t.Context(), wait)
			defer cancel()
			started := time.Now()
			if handOffCrawlOrder(
				ctx,
				make(chan CrawlOrderDelivery),
				CrawlOrderDelivery{},
				registry,
			) {
				t.Fatal("blocked handoff reported delivery")
			}
			if elapsed := time.Since(started); elapsed < wait {
				t.Fatalf("handoff ended after %s, before cancellation", elapsed)
			}
		})
	}
}

type blockedHandoffClient struct {
	mutex         sync.Mutex
	orders        []*crawlrpc.CrawlOrderMessage
	registrations int
}

func (c *blockedHandoffClient) StreamOrders(
	ctx context.Context,
	_ *crawlrpc.WorkerRegistration,
	_ ...grpc.CallOption,
) (grpc.ServerStreamingClient[crawlrpc.CrawlOrderMessage], error) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.registrations++
	orders := c.orders
	c.orders = nil

	return &blockedHandoffStream{ctx: ctx, orders: orders}, nil
}

func (*blockedHandoffClient) AckOrder(
	context.Context,
	*crawlrpc.OrderAck,
	...grpc.CallOption,
) (*crawlrpc.OrderAckResult, error) {
	return &crawlrpc.OrderAckResult{}, nil
}

func (*blockedHandoffClient) Heartbeat(
	_ context.Context,
	heartbeat *crawlrpc.WorkerHeartbeat,
	_ ...grpc.CallOption,
) (*crawlrpc.WorkerHeartbeatResult, error) {
	return &crawlrpc.WorkerHeartbeatResult{
		RenewedLeaseIds:      append([]string(nil), heartbeat.GetActiveLeaseIds()...),
		LeaseTtlMilliseconds: 100,
	}, nil
}

func (c *blockedHandoffClient) registrationTotal() int {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	return c.registrations
}

type blockedHandoffStream struct {
	grpc.ClientStream
	ctx    context.Context
	orders []*crawlrpc.CrawlOrderMessage
}

func (s *blockedHandoffStream) Recv() (*crawlrpc.CrawlOrderMessage, error) {
	if len(s.orders) > 0 {
		order := s.orders[0]
		s.orders = s.orders[1:]

		return order, nil
	}
	<-s.ctx.Done()

	return nil, io.EOF
}

func (s *blockedHandoffStream) Context() context.Context {
	return s.ctx
}

func TestBlockedOrderHandoffReconnectsOrderStream(t *testing.T) {
	restoreHeartbeat := orderHeartbeatInterval
	t.Cleanup(func() { orderHeartbeatInterval = restoreHeartbeat })
	orderHeartbeatInterval = 5 * time.Millisecond
	fastOrderRetries(t)
	orderData, err := yagocrawlcontract.MarshalCrawlOrder(yagocrawlcontract.CrawlOrder{
		Profile: yagocrawlcontract.NewCrawlProfile(yagocrawlcontract.CrawlProfile{Name: "handoff"}),
	})
	if err != nil {
		t.Fatal(err)
	}
	client := &blockedHandoffClient{orders: []*crawlrpc.CrawlOrderMessage{
		{OrderJson: orderData, LeaseId: "lease-accepted"},
		{OrderJson: orderData, LeaseId: "lease-waiting"},
	}}
	ctx, cancel := context.WithCancel(t.Context())
	session := &recordingFetchStartSession{stop: cancel}
	receiver := NewGRPCOrderReceiver(
		ctx,
		client,
		"worker-at-run-capacity",
		nil,
		WithWorkerLeaseSession("process-session", crawllease.NewGrantRegistry(t.Context(), 2)),
		WithFetchStartSession(session),
	)
	if first := awaitOrder(t, receiver); first.LeaseID != "lease-accepted" {
		t.Fatalf("first delivered lease = %q", first.LeaseID)
	}
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatalf("blocked handoff did not reconnect: events %v", session.snapshot())
	}
	if events := session.snapshot(); !reflect.DeepEqual(events[:3], []string{
		"connected",
		"disconnected",
		"connected",
	}) {
		t.Fatalf("fetch-start session events = %v", events)
	}
	if registrations := client.registrationTotal(); registrations != 2 {
		t.Fatalf("order stream registrations = %d, want 2", registrations)
	}
	drainUntilClosed(t, receiver)
}

package crawlbroker

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/D4rk4/yago/yagocrawlcontract/crawlrpc"
	"github.com/D4rk4/yago/yagonode/internal/boltvault"
)

func TestCrawlBrokerCloseWaitsForActiveAcknowledgment(t *testing.T) {
	storage, err := boltvault.Open(filepath.Join(t.TempDir(), "crawl-state.db"), 0)
	if err != nil {
		t.Fatalf("open crawl state: %v", err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	broker, err := Open(Config{ListenAddr: "127.0.0.1:0"}, storage, nil)
	if err != nil {
		t.Fatalf("open crawl broker: %v", err)
	}
	t.Cleanup(broker.Close)
	leaseID := leaseOneForSession(t, broker.Orders, "active-ack", "worker", "session")
	connection, err := grpc.NewClient(
		broker.listener.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("connect crawl client: %v", err)
	}
	t.Cleanup(func() { _ = connection.Close() })

	broker.Orders.leaseMutation.Lock()
	var unlockOnce sync.Once
	unlock := func() { unlockOnce.Do(broker.Orders.leaseMutation.Unlock) }
	t.Cleanup(unlock)
	acknowledged := make(chan error, 1)
	go func() {
		_, err := crawlrpc.NewCrawlExchangeClient(connection).AckOrder(
			context.Background(),
			&crawlrpc.OrderAck{LeaseId: leaseID, WorkerId: "worker", WorkerSessionId: "session"},
		)
		acknowledged <- err
	}()
	waitForHandlerStack(t, "sync.(*RWMutex).Lock", "ackLeaseWithOwner")
	closed := make(chan error, 1)
	go func() {
		broker.Close()
		closed <- storage.Close()
	}()
	select {
	case <-acknowledged:
	case <-time.After(10 * time.Second):
		t.Fatal("server did not stop the acknowledgment transport")
	}
	waitForHandlerStack(t, "sync.(*RWMutex).Lock", "ackLeaseWithOwner")
	waitForHandlerStack(t, "sync.(*WaitGroup).Wait", "google.golang.org/grpc.(*Server).stop")
	select {
	case <-closed:
		t.Fatal("broker closed while the acknowledgment handler was active")
	default:
	}
	if _, err := broker.Orders.Depth(context.Background()); err != nil {
		t.Fatalf("crawl state closed while the acknowledgment handler was active: %v", err)
	}
	unlock()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("close crawl state: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("broker did not close after the acknowledgment handler returned")
	}
	if _, err := broker.Orders.Depth(context.Background()); err == nil {
		t.Fatal("crawl state remained open after broker shutdown")
	}
}

func waitForHandlerStack(t *testing.T, required ...string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		buffer := make([]byte, 1<<20)
		written := runtime.Stack(buffer, true)
		for _, stack := range strings.Split(string(buffer[:written]), "\n\n") {
			matched := true
			for _, part := range required {
				matched = matched && strings.Contains(stack, part)
			}
			if matched {
				return
			}
		}
		runtime.Gosched()
	}
	t.Fatalf("goroutine stack not found: %v", required)
}

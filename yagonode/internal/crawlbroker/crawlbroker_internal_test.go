package crawlbroker

import (
	"context"
	"errors"
	"log"
	"log/slog"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/boltvault"
	"github.com/D4rk4/yago/yagonode/internal/memvault"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestOpenServesAndCloses(t *testing.T) {
	v, err := memvault.Open(0)
	if err != nil {
		t.Fatalf("memvault: %v", err)
	}
	t.Cleanup(func() { _ = v.Close() })

	broker, err := Open(Config{ListenAddr: "127.0.0.1:0"}, v, nil)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(broker.Close)
	if broker.Orders == nil || broker.Ingest == nil {
		t.Fatal("broker ports must be wired")
	}
	if maximum := broker.Control.MaximumActiveRuns(); maximum != yagocrawlcontract.DefaultActiveCrawlRunConcurrency {
		t.Fatalf(
			"default maximum active runs = %d, want %d",
			maximum,
			yagocrawlcontract.DefaultActiveCrawlRunConcurrency,
		)
	}
	broker.Close()
}

func TestNilCrawlBrokerCloseIsSafe(t *testing.T) {
	var broker *CrawlBroker
	broker.Close()
}

func TestCrawlBrokerCloseWaitsForLeaseSweep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		set := withClock(t)
		base := time.Unix(1_000, 0)
		set(base)
		queue := memQueue(t)
		queue.leaseTTL = time.Minute
		leaseOne(t, queue, "stale", "worker")
		set(base.Add(2 * time.Minute))

		started := make(chan struct{})
		release := make(chan struct{})
		previousHook := afterLeaseRequeueChunk
		afterLeaseRequeueChunk = func() {
			close(started)
			<-release
		}
		t.Cleanup(func() { afterLeaseRequeueChunk = previousHook })

		ctx, cancel := context.WithCancel(context.Background())
		tick := make(chan time.Time)
		broker := &CrawlBroker{cancel: cancel, sweepDone: startLeaseSweep(ctx, queue, tick)}
		tick <- base
		<-started
		closed := make(chan struct{})
		go func() {
			broker.Close()
			close(closed)
		}()
		synctest.Wait()
		select {
		case <-closed:
			close(release)
			t.Fatal("broker closed while lease sweep was active")
		default:
		}
		close(release)
		<-closed
	})
}

func TestCrawlBrokerCloseStopsIdleLeaseSweep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		queue := memQueue(t)
		ctx, cancel := context.WithCancel(context.Background())
		broker := &CrawlBroker{
			cancel:    cancel,
			sweepDone: startLeaseSweep(ctx, queue, make(chan time.Time)),
		}
		closed := make(chan struct{})
		go func() {
			broker.Close()
			close(closed)
		}()
		synctest.Wait()
		select {
		case <-closed:
		case <-time.After(time.Second):
			t.Fatal("broker did not close when lease sweep was idle")
		}
	})
}

func TestOpenReturnsListenError(t *testing.T) {
	v, err := memvault.Open(0)
	if err != nil {
		t.Fatalf("memvault: %v", err)
	}
	t.Cleanup(func() { _ = v.Close() })

	restore := listenCrawlRPC
	t.Cleanup(func() { listenCrawlRPC = restore })
	listenCrawlRPC = func(string) (net.Listener, error) { return nil, errors.New("listen failed") }

	if _, err := Open(Config{ListenAddr: ":0"}, v, nil); err == nil {
		t.Fatal("expected listen error")
	}
}

func TestOpenReturnsQueueError(t *testing.T) {
	engine := newScriptedEngine()
	engine.provisionErrors[orderBucket] = errors.New("provision failed")
	v, err := vault.New(engine)
	if err != nil {
		t.Fatalf("vault.New: %v", err)
	}

	if _, err := Open(Config{ListenAddr: "127.0.0.1:0"}, v, nil); err == nil {
		t.Fatal("expected queue registration error")
	}
}

func TestOpenReturnsControlRegistryError(t *testing.T) {
	engine := newScriptedEngine()
	engine.provisionErrors[controlDirectiveBucket] = errors.New("provision failed")
	v, err := vault.New(engine)
	if err != nil {
		t.Fatalf("vault.New: %v", err)
	}

	if _, err := Open(Config{ListenAddr: "127.0.0.1:0"}, v, nil); err == nil {
		t.Fatal("expected control registry error")
	}
}

func TestOpenReturnsControlCompletionReplayError(t *testing.T) {
	engine := newScriptedEngine()
	engine.scanErrors[leaseControlTargetBucket] = errors.New("scan failed")
	v, err := vault.New(engine)
	if err != nil {
		t.Fatalf("vault.New: %v", err)
	}

	if _, err := Open(Config{ListenAddr: "127.0.0.1:0"}, v, nil); err == nil {
		t.Fatal("expected control completion replay error")
	}
}

func TestOpenSurfacesExpiredLeaseReclaimError(t *testing.T) {
	engine := &leaseSweepFailureEngine{scriptedEngine: newScriptedEngine()}
	v, err := vault.New(engine)
	if err != nil {
		t.Fatalf("vault.New: %v", err)
	}

	if _, err := Open(Config{ListenAddr: "127.0.0.1:0"}, v, nil); err == nil {
		t.Fatal("expected lease reclaim error")
	}
}

func TestOpenSurfacesWorkerLeaseCatalogError(t *testing.T) {
	engine := newScriptedEngine()
	engine.scanErrors[leaseBucket] = errors.New("scan failed")
	v, err := vault.New(engine)
	if err != nil {
		t.Fatalf("vault.New: %v", err)
	}

	if _, err := Open(Config{ListenAddr: "127.0.0.1:0"}, v, nil); err == nil {
		t.Fatal("expected worker lease catalog error")
	}
}

type leaseSweepFailureEngine struct {
	*scriptedEngine
	views int
}

func (engine *leaseSweepFailureEngine) View(
	ctx context.Context,
	read func(vault.EngineTxn) error,
) error {
	err := engine.scriptedEngine.View(ctx, read)
	engine.views++
	if err == nil && engine.views == 3 {
		engine.scanErrors[leaseBucket] = errors.New("scan failed")
	}

	return err
}

func TestOpenRequeuesOnlyExpiredLeasesAndPreservesWorkerReplay(t *testing.T) {
	set := withClock(t)
	base := time.Unix(10_000, 0)
	set(base)
	path := filepath.Join(t.TempDir(), "node.db")
	storage, err := boltvault.Open(path, 0)
	if err != nil {
		t.Fatalf("open storage: %v", err)
	}
	first, err := Open(Config{
		ListenAddr: "127.0.0.1:0",
		LeaseTTL:   time.Minute,
	}, storage, nil)
	if err != nil {
		t.Fatalf("open first broker: %v", err)
	}
	expiredLeaseID := leaseOne(t, first.Orders, "expired", "expired-worker")
	set(base.Add(45 * time.Second))
	liveLeaseID := leaseOne(t, first.Orders, "live", "live-worker")
	first.Close()
	if err := storage.Close(); err != nil {
		t.Fatalf("close first storage: %v", err)
	}

	set(base.Add(75 * time.Second))
	storage, err = boltvault.Open(path, 0)
	if err != nil {
		t.Fatalf("reopen storage: %v", err)
	}
	second, err := Open(Config{
		ListenAddr: "127.0.0.1:0",
		LeaseTTL:   time.Minute,
	}, storage, nil)
	if err != nil {
		t.Fatalf("open second broker: %v", err)
	}
	t.Cleanup(func() {
		second.Close()
		_ = storage.Close()
	})

	if _, ok := leaseRecordFor(t, second.Orders, expiredLeaseID); ok {
		t.Fatal("expired lease remained after broker restart")
	}
	if n := pendingCount(t, second.Orders); n != 1 {
		t.Fatalf("pending = %d, want only the expired order", n)
	}
	replayed, err := second.Orders.adoptWorkerSession(
		context.Background(),
		"live-worker",
		testWorkerSessionID,
	)
	if err != nil {
		t.Fatalf("replay live worker: %v", err)
	}
	if len(replayed) != 1 || replayed[0].LeaseID != liveLeaseID {
		t.Fatalf("replayed leases = %#v, want live lease %q", replayed, liveLeaseID)
	}
	if n := pendingCount(t, second.Orders); n != 1 {
		t.Fatalf("pending after replay = %d, want expired order only", n)
	}
}

func TestSweepLeasesReclaimsExpiredOnTick(t *testing.T) {
	set := withClock(t)
	base := time.Unix(3000, 0)
	set(base)
	queue := memQueue(t)
	queue.leaseTTL = time.Minute
	_ = leaseOne(t, queue, "stale", "w1")
	set(base.Add(2 * time.Minute))

	ctx, cancel := context.WithCancel(context.Background())
	tick := make(chan time.Time)
	done := make(chan struct{})
	go func() {
		sweepLeases(ctx, queue, tick)
		close(done)
	}()

	tick <- time.Unix(0, 0)
	deadline := time.After(2 * time.Second)
	for pendingCount(t, queue) == 0 {
		select {
		case <-deadline:
			t.Fatal("expired lease was not reclaimed on tick")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("sweepLeases did not stop on cancel")
	}
}

func TestSweepLeasesLogsSweepError(t *testing.T) {
	for _, outcome := range []string{"error", "clean", "canceled"} {
		t.Run(outcome, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				testSweepLeasesLogsSweepError(t, outcome)
			})
		})
	}
}

func TestSweepLeasesLogsStorageErrorAfterCancellation(t *testing.T) {
	for _, test := range []struct {
		name        string
		failure     error
		wantWarning bool
	}{
		{name: "storage error", failure: errors.New("synthetic lease scan failure"), wantWarning: true},
		{name: "cancellation", failure: context.Canceled},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				logs := sweepLogsAfterCancellation(t, test.failure)
				if test.wantWarning {
					if strings.Count(logs, "\n") != 1 ||
						!strings.Contains(logs, "level=WARN") ||
						!strings.Contains(logs, msgSweepFailed) ||
						!strings.Contains(logs, test.failure.Error()) {
						t.Fatalf("sweep failure log = %q, want one warning with the error", logs)
					}
				} else if logs != "" {
					t.Fatalf("canceled sweep logged %q, want no log", logs)
				}
			})
		})
	}
}

func sweepLogsAfterCancellation(t *testing.T, failure error) string {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	engine := &cancelingLeaseSweepEngine{
		scriptedEngine: newScriptedEngine(), cancel: cancel, failure: failure,
	}
	storage, err := vault.New(engine)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	queue, err := newDurableOrderQueue(storage, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	output := &relocationLogWriter{logged: make(chan struct{}, 1)}
	logger := slog.Default()
	previousOutput, previousFlags := log.Writer(), log.Flags()
	slog.SetDefault(slog.New(slog.NewTextHandler(output, nil)))
	defer func() {
		slog.SetDefault(logger)
		log.SetOutput(previousOutput)
		log.SetFlags(previousFlags)
	}()
	engine.fail = true
	tick := make(chan time.Time)
	done := startLeaseSweep(ctx, queue, tick)
	tick <- time.Time{}
	<-done
	return output.output.String()
}

type cancelingLeaseSweepEngine struct {
	*scriptedEngine
	cancel  context.CancelFunc
	failure error
	fail    bool
}

func (engine *cancelingLeaseSweepEngine) View(
	ctx context.Context,
	read func(vault.EngineTxn) error,
) error {
	if engine.fail {
		engine.cancel()
		return engine.failure
	}
	return engine.scriptedEngine.View(ctx, read)
}

func testSweepLeasesLogsSweepError(t *testing.T, outcome string) {
	t.Helper()
	fixture := scriptedQueue(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	switch outcome {
	case "error":
		fixture.engine.scanErrors[leaseBucket] = errors.New("scan failed")
	case "clean":
		fixture.engine.afterViewAt = 4
		fixture.engine.afterView = cancel
	case "canceled":
		fixture.engine.afterViewAt = 1
		fixture.engine.afterView = cancel
	}
	output := &relocationLogWriter{logged: make(chan struct{}, 1)}
	logger := slog.Default()
	previousOutput, previousFlags := log.Writer(), log.Flags()
	slog.SetDefault(slog.New(slog.NewTextHandler(output, nil)))
	defer func() {
		slog.SetDefault(logger)
		log.SetOutput(previousOutput)
		log.SetFlags(previousFlags)
	}()
	tick := make(chan time.Time)
	done := startLeaseSweep(ctx, fixture.queue, tick)
	tick <- time.Time{}
	if outcome == "error" {
		select {
		case <-output.logged:
		case <-time.After(time.Second):
			cancel()
			<-done
			t.Fatal("sweep failure was not logged")
		}
		cancel()
	}
	<-done
	logs := output.output.String()
	if outcome == "error" {
		if strings.Count(logs, "\n") != 1 ||
			!strings.Contains(logs, "level=WARN") ||
			!strings.Contains(logs, msgSweepFailed) {
			t.Fatalf("sweep failure log = %q, want one warning", logs)
		}
	} else if logs != "" {
		t.Fatalf("%s sweep logged %q, want no log", outcome, logs)
	}
}

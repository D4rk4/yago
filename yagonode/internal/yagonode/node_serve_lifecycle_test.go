package yagonode

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/boltvault"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/metrichistory"
	"github.com/D4rk4/yago/yagonode/internal/metrics"
	"github.com/D4rk4/yago/yagonode/internal/peerreputation"
	"github.com/D4rk4/yago/yagonode/internal/redirectpurge"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type blockingCorpus struct {
	started chan struct{}
	release chan struct{}
}

func (b blockingCorpus) ReadStoredDocumentBatch(
	context.Context,
	string,
	int,
) (documentstore.StoredDocumentBatch, error) {
	close(b.started)
	<-b.release

	return documentstore.StoredDocumentBatch{Complete: true}, nil
}

func noopLineagePurge(context.Context, []string, []yagomodel.Hash) error { return nil }

type drainingCrawl struct {
	*crawlRuntime
	consumerStarted  chan struct{}
	consumerCanceled chan struct{}
	consumerRelease  chan struct{}
}

func (crawl *drainingCrawl) Run(ctx context.Context) {
	close(crawl.consumerStarted)
	<-ctx.Done()
	close(crawl.consumerCanceled)
	<-crawl.consumerRelease
}

type drainingRecrawlBacklog struct {
	started  chan struct{}
	canceled chan struct{}
	release  chan struct{}
}

func (backlog drainingRecrawlBacklog) PendingRecrawls(ctx context.Context) (int, error) {
	close(backlog.started)
	<-ctx.Done()
	close(backlog.canceled)
	<-backlog.release
	return defaultRecrawlSweepBatch, nil
}

type drainingRecrawlCrawl struct {
	*drainingCrawl
	backlog drainingRecrawlBacklog
}

func (crawl *drainingRecrawlCrawl) recrawlSweeper() recrawlSweeper {
	sweeper := crawl.crawlRuntime.recrawlSweeper()
	sweeper.backlog = crawl.backlog
	return sweeper
}

func dedicatedCrawlRuntime(t *testing.T, path string) *crawlRuntime {
	t.Helper()
	storageVault := openTestVault(t)
	storage, err := openNodeStorage(t.Context(), storageVault, "")
	if err != nil {
		t.Fatalf("open storage: %v", err)
	}
	runtime, err := buildCrawlRuntime(
		t.Context(),
		crawlConfig{ListenAddr: "127.0.0.1:0", StatePath: path},
		nodeIdentity(testConfig(t)),
		storage,
		storageVault,
	)
	if err != nil {
		t.Fatalf("build crawl runtime: %v", err)
	}
	t.Cleanup(runtime.Close)
	return runtime
}

func TestServeDrainsCrawlLoopsBeforeClosingCrawlState(t *testing.T) {
	for _, first := range []string{"consumer", "recrawl"} {
		t.Run(first, func(t *testing.T) {
			runtime := dedicatedCrawlRuntime(t, filepath.Join(t.TempDir(), "crawl-state.db"))
			synctest.Test(t, func(t *testing.T) {
				testServeCrawlDrain(t, runtime, first)
			})
		})
	}
}

func testServeCrawlDrain(t *testing.T, runtime *crawlRuntime, first string) {
	t.Helper()
	crawl := &drainingRecrawlCrawl{
		drainingCrawl: &drainingCrawl{
			crawlRuntime:     runtime,
			consumerStarted:  make(chan struct{}),
			consumerCanceled: make(chan struct{}),
			consumerRelease:  make(chan struct{}),
		},
		backlog: drainingRecrawlBacklog{
			started:  make(chan struct{}),
			canceled: make(chan struct{}),
			release:  make(chan struct{}),
		},
	}
	ctx, cancel := context.WithCancel(t.Context())
	restoreMainSeams(t)
	bindHTTPListener = func(*http.Server) (net.Listener, error) { return &closingListener{}, nil }
	serveHTTPListener = func(*http.Server, net.Listener) error {
		<-ctx.Done()
		return http.ErrServerClosed
	}
	shutdownHTTPServer = func(*http.Server, context.Context) error { return nil }
	done := make(chan struct{})
	var serveErr error
	go func() {
		serveErr = serve(
			ctx,
			node{announcer: fakeAnnouncer{}, sweeper: &scriptedSweeper{}, crawl: crawl},
			metrics.NewEvictionMetrics(prometheus.NewRegistry()),
			namedServer{"peer", buildServer("127.0.0.1:0", http.NotFoundHandler())},
		)
		close(done)
	}()
	defer func() {
		cancel()
		for _, release := range []chan struct{}{crawl.consumerRelease, crawl.backlog.release} {
			select {
			case <-release:
			default:
				close(release)
			}
		}
		<-done
	}()
	<-crawl.consumerStarted
	<-crawl.backlog.started
	cancel()
	<-crawl.consumerCanceled
	<-crawl.backlog.canceled
	synctest.Wait()
	assertCrawlStateOpen(t, runtime)
	if first == "consumer" {
		close(crawl.consumerRelease)
	} else {
		close(crawl.backlog.release)
	}
	synctest.Wait()
	assertCrawlStateOpen(t, runtime)
	if first == "consumer" {
		close(crawl.backlog.release)
	} else {
		close(crawl.consumerRelease)
	}
	<-done
	if serveErr != nil {
		t.Fatalf("serve: %v", serveErr)
	}
	if _, err := runtime.broker.Orders.Depth(context.Background()); err == nil {
		t.Fatal("crawl state remained open after shutdown")
	}
}

func assertCrawlStateOpen(t *testing.T, runtime *crawlRuntime) {
	t.Helper()
	if _, err := runtime.broker.Orders.Depth(context.Background()); err != nil {
		t.Fatalf("crawl state closed while a crawl loop was active: %v", err)
	}
}

func TestServeStopsPeersAfterBindFailureAndListenerExit(t *testing.T) {
	for _, bindFailure := range []bool{true, false} {
		name := "listener exit"
		if bindFailure {
			name = "bind failure"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				testServePeerShutdown(t, bindFailure)
			})
		})
	}
}

func testServePeerShutdown(t *testing.T, bindFailure bool) {
	t.Helper()
	var output concurrentLogCapture
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })

	storage := openTestVault(t)
	ledger := newBlockingServePeerLedger(t, storage)
	observer, lifecycle := startServePeerWorkers(t, ledger)
	done, bindErr := startServePeerShutdown(t, bindFailure, observer, lifecycle)
	synctest.Wait()
	if bindFailure {
		select {
		case err := <-done:
			t.Fatalf("serve returned before peer reputation drained: %v", err)
		default:
		}
	}
	select {
	case <-observer.shutdownDone:
		t.Fatal("peer reputation closed before the observation completed")
	default:
	}
	select {
	case <-lifecycle.done:
		t.Fatal("peer lifecycle stopped before peer reputation drained")
	default:
	}
	close(ledger.release)
	if err := <-done; bindFailure && !errors.Is(err, bindErr) || !bindFailure && err != nil {
		t.Fatalf("serve error = %v", err)
	}
	assertServePeerWorkersStopped(t, observer, lifecycle)
	if err := storage.Close(); err != nil {
		t.Fatalf("close peer storage: %v", err)
	}
	if logs := output.String(); strings.Contains(logs, "vault closed") {
		t.Fatalf("peer shutdown logged closed vault: %s", logs)
	}
}

func startServePeerWorkers(
	t *testing.T,
	ledger *blockingServePeerLedger,
) (*peerReputationObserver, *nodePeerLifecycle) {
	t.Helper()
	observer, err := newPeerReputationObserverWithRefresh(t.Context(), ledger, nil, func() {})
	if err != nil {
		t.Fatalf("open peer reputation observer: %v", err)
	}
	observer.shutdownWait = time.Hour
	observer.Observe(t.Context(), []peerreputation.Observation{{
		Peer: "peer", NetworkGroup: "group", Outcome: peerreputation.OutcomeSuccess,
		ObservedAt: time.Unix(1, 0).UTC(),
	}})
	<-ledger.started
	sink := &controlledNodePeerLifecycleSink{
		started: make(chan string, 1), release: make(chan struct{}),
	}
	lifecycle := newNodePeerLifecycle(t.Context(), sink, nil)
	lifecycle.ConfirmReachable(t.Context(), yagomodel.Hash("AAAAAAAAAAAA"))
	<-sink.started
	t.Cleanup(func() {
		close(sink.release)
		select {
		case <-ledger.release:
		default:
			close(ledger.release)
		}
		observer.Close()
		lifecycle.Close()
	})
	return observer, lifecycle
}

func startServePeerShutdown(
	t *testing.T,
	bindFailure bool,
	observer *peerReputationObserver,
	lifecycle *nodePeerLifecycle,
) (<-chan error, error) {
	t.Helper()
	bindErr := errors.New("bind failed")
	restoreMainSeams(t)
	bindHTTPListener = func(*http.Server) (net.Listener, error) {
		if bindFailure {
			return nil, bindErr
		}
		return &closingListener{}, nil
	}
	serveHTTPListener = func(*http.Server, net.Listener) error { return http.ErrServerClosed }
	done := make(chan error, 1)
	go func() {
		done <- serve(t.Context(), node{
			announcer: fakeAnnouncer{}, sweeper: &scriptedSweeper{},
			peerEvents: observer, peerLifecycle: lifecycle,
		}, metrics.NewEvictionMetrics(prometheus.NewRegistry()),
			namedServer{"peer", buildServer("127.0.0.1:0", http.NotFoundHandler())})
	}()
	return done, bindErr
}

type blockingServePeerLedger struct {
	*peerreputation.ReputationLedger
	started chan struct{}
	release chan struct{}
}

func newBlockingServePeerLedger(t *testing.T, storage *vault.Vault) *blockingServePeerLedger {
	t.Helper()
	ledger, err := peerreputation.Open(storage, peerreputation.DefaultConfiguration())
	if err != nil {
		t.Fatalf("open peer reputation ledger: %v", err)
	}
	return &blockingServePeerLedger{
		ReputationLedger: ledger, started: make(chan struct{}), release: make(chan struct{}),
	}
}

func (ledger *blockingServePeerLedger) ObserveBatch(
	ctx context.Context,
	batch peerreputation.ObservationBatch,
) (peerreputation.BatchApplication, error) {
	close(ledger.started)
	<-ledger.release
	application, err := ledger.ReputationLedger.ObserveBatch(ctx, batch)
	if err != nil {
		return application, fmt.Errorf("observe peer reputation: %w", err)
	}
	return application, nil
}

func assertServePeerWorkersStopped(
	t *testing.T,
	observer *peerReputationObserver,
	lifecycle *nodePeerLifecycle,
) {
	t.Helper()
	select {
	case <-observer.done:
	default:
		t.Error("peer reputation worker remained active after serve returned")
	}
	select {
	case <-lifecycle.done:
	default:
		t.Error("peer lifecycle worker remained active after serve returned")
	}
}

func TestServeClosesCrawlStateAfterBindFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "crawl-state.db")
	runtime := dedicatedCrawlRuntime(t, path)
	if _, err := runtime.broker.Orders.Depth(t.Context()); err != nil {
		t.Fatalf("read open crawl state: %v", err)
	}
	err := serve(
		t.Context(),
		node{crawl: runtime},
		nil,
		namedServer{"peer", buildServer("invalid address", nil)},
	)
	if err == nil {
		t.Fatal("serve accepted invalid listener address")
	}
	if _, err := runtime.broker.Orders.Depth(context.Background()); err == nil {
		t.Fatal("crawl state remained open after bind failure")
	}
	reopened, err := boltvault.OpenWithLockTimeout(path, time.Second)
	if err != nil {
		t.Fatalf("reopen crawl state after bind failure: %v", err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatalf("close reopened crawl state: %v", err)
	}
}

// TestStartRedirectPurgeJoinsBeforeWaitGroupReleases pins the SERVE-LIFECYCLE-01
// fix: serve's WaitGroup must not release while the redirect purge still scans
// the corpus, so the vault can never be closed under a live scan.
func TestStartRedirectPurgeJoinsBeforeWaitGroupReleases(t *testing.T) {
	corpus := blockingCorpus{started: make(chan struct{}), release: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var background sync.WaitGroup
	startRedirectPurge(ctx, &background, node{
		redirectPurge: redirectpurge.New(corpus, openRedirectPurgeCheckpoints(t), noopLineagePurge),
	})
	<-corpus.started
	waited := make(chan struct{})
	go func() {
		background.Wait()
		close(waited)
	}()
	select {
	case <-waited:
		t.Fatal("WaitGroup released while the purge scan was still running")
	case <-time.After(50 * time.Millisecond):
	}
	close(corpus.release)
	select {
	case <-waited:
	case <-time.After(5 * time.Second):
		t.Fatal("WaitGroup did not release after the purge finished")
	}
}

// TestStartCrawlScheduleLoopBalancesWaitGroup proves the schedule loop is
// tracked and releases its WaitGroup entry when the loop exits; an unbalanced
// Add would deadlock every serve shutdown.
func TestStartCrawlScheduleLoopBalancesWaitGroup(t *testing.T) {
	var background sync.WaitGroup
	startCrawlScheduleLoop(context.Background(), &background, node{})
	waited := make(chan struct{})
	go func() {
		background.Wait()
		close(waited)
	}()
	select {
	case <-waited:
	case <-time.After(5 * time.Second):
		t.Fatal("WaitGroup did not release after the schedule loop exited")
	}
}

// TestStartPerformanceHistorySamplerStopsAndJoins pins that stop cancels the
// sampler and returns only after its goroutine exited, so bootNode's deferred
// stop guarantees no registry gather can run once the vault is closed.
func TestStartPerformanceHistorySamplerStopsAndJoins(t *testing.T) {
	registry := prometheus.NewRegistry()
	memory := prometheus.NewGauge(prometheus.GaugeOpts{Name: "process_resident_memory_bytes"})
	process := prometheus.NewCounter(prometheus.CounterOpts{Name: "process_cpu_seconds_total"})
	registry.MustRegister(memory, process)
	memory.Set(64 << 20)
	process.Add(1)
	sampler := metrichistory.New(registry, 2, nil)
	stop := startPerformanceHistorySampler(context.Background(), sampler)
	series := sampler.Series()
	var memoryPoints, processPoints int
	for _, current := range series {
		switch current.Name {
		case metrichistory.SeriesProcessMemory:
			memoryPoints = len(current.Points)
		case metrichistory.SeriesProcessCPU:
			processPoints = len(current.Points)
		}
	}
	if memoryPoints != 1 || processPoints != 0 {
		t.Fatalf("startup points = memory:%d cpu:%d", memoryPoints, processPoints)
	}
	stop()
}

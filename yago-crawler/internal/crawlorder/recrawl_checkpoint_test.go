package crawlorder_test

import (
	"context"
	"crypto/sha256"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/D4rk4/yago/yago-crawler/internal/boundedqueue"
	"github.com/D4rk4/yago/yago-crawler/internal/crawlorder"
	"github.com/D4rk4/yago/yago-crawler/internal/frontier"
	"github.com/D4rk4/yago/yago-crawler/internal/frontiercheckpoint"
	"github.com/D4rk4/yago/yagocrawlcontract"
)

type recrawlProgressReporter struct {
	captureReporter
	started chan struct{}
	once    sync.Once
}

func (reporter *recrawlProgressReporter) ReportRun(
	ctx context.Context,
	report crawlorder.RunReport,
) {
	reporter.captureReporter.ReportRun(ctx, report)
	reporter.once.Do(func() { close(reporter.started) })
}

func TestRecrawlRecoveryBoundsCheckpointPages(t *testing.T) {
	for _, tc := range []struct {
		name     string
		priority yagocrawlcontract.CrawlOrderPriority
		recrawl  bool
		pending  int
		budget   int
	}{
		{"normal ordinary", yagocrawlcontract.CrawlOrderPriorityNormal, false, 2, 8},
		{"normal recrawl", yagocrawlcontract.CrawlOrderPriorityNormal, true, 1, 1},
		{"automatic ordinary", yagocrawlcontract.CrawlOrderPriorityAutomaticDiscovery, false, 2, 8},
		{"automatic recrawl", yagocrawlcontract.CrawlOrderPriorityAutomaticDiscovery, true, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkpoint := openConsumerCheckpoint(t)
			order := recrawlCheckpointOrder(tc.name, tc.priority, tc.recrawl)
			stageRecrawlCheckpoint(t, checkpoint, order)
			queue := boundedqueue.NewBoundedQueue[crawlorder.CrawlOrderDelivery](1)
			work := frontier.NewFrontier(4, nil, frontier.WithCheckpoint(checkpoint))
			reporter := &recrawlProgressReporter{started: make(chan struct{})}
			consumer := crawlorder.NewCrawlOrderConsumer(queue, work).WithProgressReporter(reporter)
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() { consumer.Run(ctx); close(done) }()
			t.Cleanup(func() { cancel(); <-done; consumer.WaitForSettlements() })
			acked := make(chan struct{})
			if err := queue.Publish(ctx, crawlorder.CrawlOrderDelivery{
				Order: order, Ack: func(context.Context) error { close(acked); return nil },
			}); err != nil {
				t.Fatal(err)
			}
			waitRecrawlSignal(t, reporter.started, "recovered run did not start")
			assertRecrawlCheckpoint(t, checkpoint, order, tc.pending)
			for range tc.pending {
				work.Done(receiveConsumerJob(t, work), successfulPageOutcome())
			}
			waitRecrawlSignal(t, acked, "recovered run did not settle")
			assertRecrawlReportBudgets(t, reporter.snapshot(), tc.budget)
		})
	}
}

func TestRecrawlSeedsPositiveDepthAtRoot(t *testing.T) {
	for _, tc := range []struct {
		name      string
		recrawl   bool
		depth     int
		wantDepth int
	}{
		{"recrawl positive depth", true, 1, 0},
		{"recrawl root depth", true, 0, 0},
		{"ordinary positive depth", false, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkpoint := openConsumerCheckpoint(t)
			order := recrawlCheckpointOrder(
				tc.name,
				yagocrawlcontract.CrawlOrderPriorityNormal,
				tc.recrawl,
			)
			order.Requests[0].Depth = tc.depth
			work := frontier.NewFrontier(1, nil, frontier.WithCheckpoint(checkpoint))
			reporter, acked := startRecrawlOrder(t, work, order)
			waitRecrawlSignal(t, reporter.started, "run did not start")
			job := receiveConsumerJob(t, work)
			if job.URL != order.Requests[0].URL || job.Depth != tc.wantDepth {
				t.Fatalf("frontier job = %+v, want requested URL at depth %d", job, tc.wantDepth)
			}
			if order.Requests[0].Depth != tc.depth {
				t.Fatalf("original request depth = %d, want %d", order.Requests[0].Depth, tc.depth)
			}
			work.Done(job, successfulPageOutcome())
			waitRecrawlSignal(t, acked, "run did not settle")
			if err := work.CheckpointFailure(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestAutomaticMultiRequestRecrawlFreshBudget(t *testing.T) {
	for _, tc := range []struct {
		name     string
		recrawl  bool
		sameHost bool
		want     []string
	}{
		{"recrawl", true, false, []string{"https://first.example/", "https://second.example/"}},
		{"ordinary", false, false, []string{"https://first.example/"}},
		{"recrawl same host", true, true, []string{"https://first.example/"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			order := automaticMultiRequestOrder(tc.name, tc.recrawl)
			if tc.sameHost {
				order.Requests[1].URL = "https://first.example/second"
			}
			work := frontier.NewFrontier(4, nil)
			reporter, acked := startRecrawlOrder(t, work, order)
			waitRecrawlSignal(t, reporter.started, "fresh run did not start")
			assertRecrawlJobs(t, work, tc.want)
			waitRecrawlSignal(t, acked, "fresh run did not settle")
			assertRecrawlReportBudgets(t, reporter.snapshot(), order.EffectiveMaxPagesPerRun(0))
		})
	}
}

func TestAutomaticMultiRequestRecrawlRecoveryBudget(t *testing.T) {
	for _, stage := range []string{"in-progress", "completed"} {
		for _, tc := range []struct {
			name    string
			recrawl bool
			want    []string
		}{
			{"recrawl", true, []string{"https://first.example/", "https://second.example/"}},
			{"ordinary", false, []string{"https://first.example/"}},
		} {
			t.Run(stage+"/"+tc.name, func(t *testing.T) {
				checkpoint := openConsumerCheckpoint(t)
				order := automaticMultiRequestOrder(stage+tc.name, tc.recrawl)
				stageAutomaticMultiRequestCheckpoint(t, checkpoint, order, stage == "completed")
				work := frontier.NewFrontier(4, nil, frontier.WithCheckpoint(checkpoint))
				reporter, acked := startRecrawlOrder(t, work, order)
				waitRecrawlSignal(t, reporter.started, "recovered run did not start")
				assertAutomaticMultiRequestCheckpoint(t, checkpoint, order, tc.want)
				assertRecrawlJobs(t, work, tc.want)
				waitRecrawlSignal(t, acked, "recovered run did not settle")
				assertRecrawlReportBudgets(t, reporter.snapshot(), len(tc.want))
			})
		}
	}
}

func assertAutomaticMultiRequestCheckpoint(
	t *testing.T,
	checkpoint *frontiercheckpoint.FrontierCheckpoint,
	order yagocrawlcontract.CrawlOrder,
	want []string,
) {
	t.Helper()
	snapshot, err := checkpoint.Load(t.Context(), order.Provenance)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Counters.Pending != uint64(len(want)) ||
		snapshot.Counters.Pages-snapshot.BudgetDiscardedPages != uint64(len(want)) ||
		len(snapshot.Outstanding) != len(want) || snapshot.Tally.Duplicates != 0 {
		t.Fatalf(
			"recovered checkpoint = %+v, want %d pages without duplicates",
			snapshot,
			len(want),
		)
	}
	for index, page := range snapshot.Outstanding {
		if page.URL != want[index] {
			t.Fatalf("recovered page %d = %q, want %q", index, page.URL, want[index])
		}
	}
}

func automaticMultiRequestOrder(name string, recrawl bool) yagocrawlcontract.CrawlOrder {
	maximum := 8
	profile := yagocrawlcontract.NewCrawlProfile(yagocrawlcontract.CrawlProfile{
		Scope: yagocrawlcontract.ScopeWide, URLMustMatch: yagocrawlcontract.MatchAll,
		MaxDepth: 2, MaxPagesPerHost: 1, MaxPagesPerRun: &maximum,
	})
	return yagocrawlcontract.CrawlOrder{
		Recrawl: recrawl, Priority: yagocrawlcontract.CrawlOrderPriorityAutomaticDiscovery,
		Profile: profile, Provenance: []byte(name),
		Requests: []yagocrawlcontract.CrawlRequest{
			{URL: "https://first.example/", ProfileHandle: profile.Handle},
			{URL: "https://second.example/", ProfileHandle: profile.Handle},
		},
	}
}

func startRecrawlOrder(
	t *testing.T,
	work *frontier.Frontier,
	order yagocrawlcontract.CrawlOrder,
) (*recrawlProgressReporter, <-chan struct{}) {
	t.Helper()
	queue := boundedqueue.NewBoundedQueue[crawlorder.CrawlOrderDelivery](1)
	reporter := &recrawlProgressReporter{started: make(chan struct{})}
	consumer := crawlorder.NewCrawlOrderConsumer(queue, work).WithProgressReporter(reporter)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { consumer.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done; consumer.WaitForSettlements() })
	acked := make(chan struct{})
	if err := queue.Publish(ctx, crawlorder.CrawlOrderDelivery{
		Order: order, Ack: func(context.Context) error { close(acked); return nil },
	}); err != nil {
		t.Fatal(err)
	}
	return reporter, acked
}

func assertRecrawlJobs(t *testing.T, work *frontier.Frontier, want []string) {
	t.Helper()
	got := make([]string, 0, len(want))
	for range want {
		job := receiveConsumerJob(t, work)
		got = append(got, job.URL)
		work.Done(job, successfulPageOutcome())
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("frontier jobs = %v, want %v", got, want)
	}
}

func stageAutomaticMultiRequestCheckpoint(
	t *testing.T,
	checkpoint *frontiercheckpoint.FrontierCheckpoint,
	order yagocrawlcontract.CrawlOrder,
	completed bool,
) {
	t.Helper()
	encoded, err := yagocrawlcontract.MarshalCrawlOrder(order)
	if err != nil {
		t.Fatal(err)
	}
	identity := sha256.Sum256(encoded)
	observed := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	pages := []frontiercheckpoint.Page{
		{
			URL: order.Requests[0].URL, Host: "first.example", ProfileHandle: order.Profile.Handle,
			ObservationID: "first", ObservedAt: observed, Index: true,
		},
		{
			URL: order.Requests[1].URL, Host: "second.example", ProfileHandle: order.Profile.Handle,
			ObservationID: "second", ObservedAt: observed, Index: true,
		},
	}
	if err := checkpoint.BeginSeedManifest(
		t.Context(), order.Provenance, identity[:], order.Priority, pages,
	); err != nil {
		t.Fatal(err)
	}
	decisions := []frontiercheckpoint.SeedDecision{{Page: pages[0], Admit: true}}
	if completed {
		decisions = append(decisions, frontiercheckpoint.SeedDecision{Page: pages[1], Admit: true})
	}
	result, err := checkpoint.AdmitSeedBatch(
		t.Context(), order.Provenance, frontiercheckpoint.SeedBatch{Decisions: decisions},
	)
	if err != nil || result.Admitted != len(decisions) {
		t.Fatalf("stage seed batch = %+v, %v", result, err)
	}
	if completed {
		if err := checkpoint.FinishSeeding(
			t.Context(),
			order.Provenance,
			yagocrawlcontract.CrawlRunTally{},
		); err != nil {
			t.Fatal(err)
		}
	}
}

func recrawlCheckpointOrder(
	name string,
	priority yagocrawlcontract.CrawlOrderPriority,
	recrawl bool,
) yagocrawlcontract.CrawlOrder {
	maximum := 8
	profile := yagocrawlcontract.NewCrawlProfile(yagocrawlcontract.CrawlProfile{
		Scope: yagocrawlcontract.ScopeDomain, URLMustMatch: yagocrawlcontract.MatchAll,
		MaxDepth: 2, MaxPagesPerHost: 8, MaxPagesPerRun: &maximum,
	})

	return yagocrawlcontract.CrawlOrder{
		Recrawl: recrawl, Priority: priority, Profile: profile, Provenance: []byte(name),
		Requests: []yagocrawlcontract.CrawlRequest{{
			URL: "https://example.org/requested", ProfileHandle: profile.Handle,
		}},
	}
}

func stageRecrawlCheckpoint(
	t *testing.T,
	checkpoint *frontiercheckpoint.FrontierCheckpoint,
	order yagocrawlcontract.CrawlOrder,
) {
	t.Helper()
	encoded, err := yagocrawlcontract.MarshalCrawlOrder(order)
	if err != nil {
		t.Fatal(err)
	}
	identity := sha256.Sum256(encoded)
	if err := checkpoint.Begin(
		t.Context(),
		order.Provenance,
		identity[:],
		order.Priority,
	); err != nil {
		t.Fatal(err)
	}
	observed := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	pages := []frontiercheckpoint.Page{
		{
			URL: order.Requests[0].URL, Host: "example.org", ProfileHandle: order.Profile.Handle,
			ObservationID: "first", ObservedAt: observed, Index: true,
		},
		{
			URL:           "https://example.org/extra",
			Host:          "example.org",
			ProfileHandle: order.Profile.Handle,
			ObservationID: "second",
			ObservedAt:    observed,
			Index:         true,
		},
	}
	admitted, err := checkpoint.Admit(t.Context(), order.Provenance, pages)
	if err != nil || admitted != 2 {
		t.Fatalf("checkpoint admission = %d, %v", admitted, err)
	}
	if err := checkpoint.FinishSeeding(
		t.Context(),
		order.Provenance,
		yagocrawlcontract.CrawlRunTally{},
	); err != nil {
		t.Fatal(err)
	}
}

func assertRecrawlCheckpoint(
	t *testing.T,
	checkpoint *frontiercheckpoint.FrontierCheckpoint,
	order yagocrawlcontract.CrawlOrder,
	want int,
) {
	t.Helper()
	snapshot, err := checkpoint.Load(t.Context(), order.Provenance)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Outstanding) != want || snapshot.Counters.Pending != uint64(want) ||
		snapshot.Outstanding[0].URL != order.Requests[0].URL {
		t.Fatalf("recovered checkpoint = %+v, want %d pending pages", snapshot, want)
	}
}

func waitRecrawlSignal(t *testing.T, signal <-chan struct{}, failure string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(3 * time.Second):
		t.Fatal(failure)
	}
}

func assertRecrawlReportBudgets(t *testing.T, reports []crawlorder.RunReport, want int) {
	t.Helper()
	if len(reports) == 0 {
		t.Fatal("run reports missing")
	}
	for _, report := range reports {
		if report.MaxPagesPerRun != want {
			t.Fatalf("reported budget = %d, want %d", report.MaxPagesPerRun, want)
		}
	}
}

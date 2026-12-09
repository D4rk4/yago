package main

import (
	"context"
	"net/http"
	"net/url"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/D4rk4/yago/yago-crawler/internal/crawlorder"
	"github.com/D4rk4/yago/yago-crawler/internal/frontier"
	"github.com/D4rk4/yago/yago-crawler/internal/pagefetch"
	"github.com/D4rk4/yago/yago-crawler/internal/pageindex"
	"github.com/D4rk4/yago/yago-crawler/internal/pipeline"
	"github.com/D4rk4/yago/yagocrawlcontract"
)

type recrawlPageSource struct {
	mu       sync.Mutex
	requests []pagefetch.FetchRequest
	response string
}

func (source *recrawlPageSource) Fetch(
	ctx context.Context,
	request pagefetch.FetchRequest,
) (pagefetch.FetchedPage, error) {
	source.mu.Lock()
	source.requests = append(source.requests, request)
	source.mu.Unlock()
	if source.response == "not-modified" {
		return pagefetch.FetchedPage{}, &pagefetch.NotModifiedError{}
	}
	if source.response == "redirect" && request.Target.Path == "/" {
		return pagefetch.FetchedPage{
			URL: &url.URL{
				Scheme: "https",
				Host:   "example.org",
				Path:   "/final",
			},
			HTTPStatus:  http.StatusOK,
			ContentType: "text/html",
			Body:        []byte(`<html><body><a href="/child">child</a></body></html>`),
		}, nil
	}
	if source.response == "sitemap" {
		return pagefetch.FetchedPage{
			URL:         request.Target,
			HTTPStatus:  http.StatusOK,
			ContentType: "application/xml",
			Body: []byte(
				`<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><url><loc>https://example.org/child</loc></url></urlset>`,
			),
		}, nil
	}
	return htmlPageSource(map[string]string{
		"/":      `<a href="/child">child</a>`,
		"/child": `<a href="/child">child</a>`,
	})(ctx, request.Target)
}

func (source *recrawlPageSource) seen() []pagefetch.FetchRequest {
	source.mu.Lock()
	defer source.mu.Unlock()

	return append([]pagefetch.FetchRequest(nil), source.requests...)
}

type recrawlProgressReporter struct {
	mu      sync.Mutex
	reports []crawlorder.RunReport
	started chan struct{}
	once    sync.Once
}

func (reporter *recrawlProgressReporter) ReportRun(
	_ context.Context,
	report crawlorder.RunReport,
) {
	reporter.mu.Lock()
	reporter.reports = append(reporter.reports, report)
	reporter.mu.Unlock()
	reporter.once.Do(func() { close(reporter.started) })
}

func (reporter *recrawlProgressReporter) snapshot() []crawlorder.RunReport {
	reporter.mu.Lock()
	defer reporter.mu.Unlock()

	return append([]crawlorder.RunReport(nil), reporter.reports...)
}

func TestRecrawlPipelineFetchesOnlyRequestedPage(t *testing.T) {
	for _, tc := range []struct {
		name     string
		recrawl  bool
		response string
		depth    int
		want     []string
	}{
		{"recrawl HTML", true, "html", 0, []string{"https://example.org/"}},
		{"ordinary HTML", false, "html", 0, []string{"https://example.org/", "https://example.org/child"}},
		{"recrawl positive depth", true, "html", 1, []string{"https://example.org/"}},
		{"ordinary positive depth", false, "html", 1, []string{"https://example.org/"}},
		{"recrawl redirected HTML", true, "redirect", 0, []string{"https://example.org/"}},
		{"ordinary redirected HTML", false, "redirect", 0, []string{"https://example.org/", "https://example.org/child"}},
		{"recrawl sitemap", true, "sitemap", 0, []string{"https://example.org/"}},
		{"ordinary sitemap", false, "sitemap", 0, []string{"https://example.org/", "https://example.org/child"}},
		{"recrawl not modified", true, "not-modified", 0, []string{"https://example.org/"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			queue := make(observationOrders, 1)
			work := frontier.NewFrontier(4, nil)
			reporter := &recrawlProgressReporter{started: make(chan struct{})}
			consumer := crawlorder.NewCrawlOrderConsumer(queue, work).WithProgressReporter(reporter)
			source := &recrawlPageSource{response: tc.response}
			emitter := &recrawlEmitter{}
			worker := pipeline.NewPipeline(work, source, pageindex.NewIndexBuilder(), emitter,
				pipeline.WithNotModifiedEmitter(emitter))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			consumerDone := make(chan struct{})
			go func() { consumer.Run(ctx); close(consumerDone) }()

			maximum := 8
			profile := yagocrawlcontract.NewCrawlProfile(yagocrawlcontract.CrawlProfile{
				Name: "test", Scope: yagocrawlcontract.ScopeDomain,
				URLMustMatch: yagocrawlcontract.MatchAll, MaxDepth: 1,
				MaxPagesPerHost: yagocrawlcontract.UnlimitedPagesPerHost,
				MaxPagesPerRun:  &maximum, Formats: yagocrawlcontract.DefaultFormatToggles(),
			})
			request := yagocrawlcontract.CrawlRequest{
				URL:           "https://example.org/",
				Depth:         tc.depth,
				ProfileHandle: profile.Handle,
			}
			if tc.response == "not-modified" {
				request.ConditionalFetch = &yagocrawlcontract.ConditionalFetch{
					Validators: yagocrawlcontract.HTTPValidators{ETag: `"v1"`},
					Revision: yagocrawlcontract.DocumentRevision{
						ContentHash: "content", ExtractionGeneration: 1,
						FetchedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
					},
				}
			}
			acked := make(chan struct{})
			queue <- crawlorder.CrawlOrderDelivery{
				Order: yagocrawlcontract.CrawlOrder{
					Recrawl: tc.recrawl, Provenance: []byte(tc.name), Profile: profile,
					Requests: []yagocrawlcontract.CrawlRequest{request},
				},
				Ack: func(context.Context) error { close(acked); return nil },
			}
			awaitRuntimePolicySignal(t, reporter.started, "run did not start")
			workerDone := make(chan struct{})
			go func() { worker.RunWorkers(ctx, ctx, 1); close(workerDone) }()
			awaitRuntimePolicySignal(t, acked, "run did not complete")
			cancel()
			<-consumerDone
			<-workerDone
			consumer.WaitForSettlements()
			assertRecrawlPipelineResult(t, source, emitter, request, tc.want)
			wantBudget := 8
			if tc.recrawl {
				wantBudget = 1
			}
			assertRecrawlReportBudgets(t, reporter.snapshot(), wantBudget)
		})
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

func assertRecrawlPipelineResult(
	t *testing.T,
	source *recrawlPageSource,
	emitter *recrawlEmitter,
	request yagocrawlcontract.CrawlRequest,
	want []string,
) {
	t.Helper()
	requests := source.seen()
	fetched := make([]string, 0, len(requests))
	for _, fetchedRequest := range requests {
		fetched = append(fetched, fetchedRequest.Target.String())
	}
	if !reflect.DeepEqual(fetched, want) {
		t.Fatalf("fetched URLs = %v, want %v", fetched, want)
	}
	if request.ConditionalFetch != nil &&
		requests[0].Validators != request.ConditionalFetch.Validators {
		t.Fatalf(
			"validators = %+v, want %+v",
			requests[0].Validators,
			request.ConditionalFetch.Validators,
		)
	}
	wantObservations := 0
	if request.ConditionalFetch != nil {
		wantObservations = 1
	}
	documents, observations := emitter.recorded()
	if len(observations) != wantObservations {
		t.Fatalf("not-modified observations = %d, want %d", len(observations), wantObservations)
	}
	if request.ConditionalFetch != nil && len(documents) != 0 {
		t.Fatalf("not-modified documents = %d, want 0", len(documents))
	}
}

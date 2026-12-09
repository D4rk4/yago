package pipeline_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"testing"

	"github.com/D4rk4/yago/yago-crawler/internal/crawljob"
	"github.com/D4rk4/yago/yago-crawler/internal/ingest"
	"github.com/D4rk4/yago/yago-crawler/internal/pagefetch"
	"github.com/D4rk4/yago/yago-crawler/internal/pageindex"
	"github.com/D4rk4/yago/yago-crawler/internal/pipeline"
)

type redirectBatchSink chan ingest.IngestBatch

func (s redirectBatchSink) Publish(_ context.Context, batch ingest.IngestBatch) error {
	s <- batch
	return nil
}

func TestPipelineEmitsRequestedURLOnlyForRedirect(t *testing.T) {
	for _, test := range []struct {
		name   string
		final  string
		source string
	}{
		{name: "redirect", final: "https://example.com/target", source: "https://example.com/source"},
		{name: "direct", final: "https://example.com/source"},
	} {
		t.Run(test.name, func(t *testing.T) {
			frontier := newRecordingFrontier()
			queue := make(redirectBatchSink, 1)
			requested := make(chan string, 1)
			crawler := pipeline.NewPipeline(
				frontier,
				fetchFunc(func(_ context.Context, target *url.URL) (pagefetch.FetchedPage, error) {
					requested <- target.String()
					final, err := url.Parse(test.final)
					if err != nil {
						return pagefetch.FetchedPage{}, fmt.Errorf("parse final URL: %w", err)
					}
					return pagefetch.FetchedPage{
						URL:         final,
						ContentType: "text/html",
						Body:        []byte("<html><body>Synthetic page</body></html>"),
					}, nil
				}),
				pageindex.NewIndexBuilder(),
				ingest.NewBatchEmitter(queue),
			)
			job := crawljob.CrawlJob{
				URL:           "https://example.com/source",
				ProfileHandle: "profile",
				Index:         true,
			}
			done := runJob(t, crawler, frontier, job)
			if got := <-requested; got != job.URL || done.work.URL != job.URL ||
				done.outcome.Indexed != 1 {
				t.Fatalf("requested=%q completed=%q outcome=%+v", got, done.work.URL, done.outcome)
			}
			batch := <-queue
			source := encodedRedirectSource(t, batch)
			if batch.SourceURL != test.final || source != test.source {
				t.Fatalf(
					"final=%q redirect source=%q, want %q and %q",
					batch.SourceURL,
					source,
					test.final,
					test.source,
				)
			}
		})
	}
}

func encodedRedirectSource(t *testing.T, batch ingest.IngestBatch) string {
	t.Helper()
	data, err := json.Marshal(batch)
	if err != nil {
		t.Fatal(err)
	}
	var encoded map[string]json.RawMessage
	if err := json.Unmarshal(data, &encoded); err != nil {
		t.Fatal(err)
	}
	var source string
	if value, found := encoded["RedirectSourceURL"]; found {
		if err := json.Unmarshal(value, &source); err != nil {
			t.Fatal(err)
		}
	}
	return source
}

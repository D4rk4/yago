package pipeline_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"testing"

	"github.com/D4rk4/yago/yago-crawler/internal/crawljob"
	"github.com/D4rk4/yago/yago-crawler/internal/ingest"
	"github.com/D4rk4/yago/yago-crawler/internal/pagefetch"
	"github.com/D4rk4/yago/yago-crawler/internal/pageindex"
	"github.com/D4rk4/yago/yago-crawler/internal/pipeline"
	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagomodel"
)

type qualityFixtureSource struct {
	body string
}

func (source qualityFixtureSource) Fetch(
	_ context.Context,
	request pagefetch.FetchRequest,
) (pagefetch.FetchedPage, error) {
	return pagefetch.FetchedPage{
		URL: request.Target, HTTPStatus: 200, ContentType: "text/html", Body: []byte(source.body),
	}, nil
}

type qualityFixtureEmitter struct {
	batches []yagocrawlcontract.IngestBatch
}

func (emitter *qualityFixtureEmitter) Emit(
	_ context.Context,
	document yagocrawlcontract.DocumentIngest,
	postings []yagomodel.RWIPosting,
	metadata yagomodel.URIMetadataRow,
	envelope ingest.Envelope,
) error {
	emitter.batches = append(emitter.batches, yagocrawlcontract.IngestBatch{
		SourceURL: envelope.SourceURL, ProfileHandle: envelope.ProfileHandle,
		Document: document, Postings: postings, Metadata: []yagomodel.URIMetadataRow{metadata},
	})
	return nil
}

func (*qualityFixtureEmitter) EmitRemoval(context.Context, ingest.Envelope) error { return nil }

func TestQualityIntakeCrawlerFixture(t *testing.T) {
	path := os.Getenv("YAGO_TEST_QUALITY_FIXTURE")
	if path == "" {
		t.Skip("node fixture not requested")
	}
	fixtures := []struct {
		url  string
		body string
	}{
		{
			"https://example.org/first",
			`<html><body><main><p>Harbor valve opens at twelve kilopascals.</p></main></body></html>`,
		},
		{
			"https://example.org/first",
			`<html><body><main><p>Harbor valve opens at twelve kilopascals.</p></main></body></html>`,
		},
		{
			"https://example.org/first",
			`<html><body><main><p>Harbor sensor measures the water level.</p></main></body></html>`,
		},
		{
			"https://example.org/first",
			`<html><body><main><p>lorem ipsum dolor sit amet consectetur adipiscing elit</p></main></body></html>`,
		},
		{
			"https://example.org/second",
			`<html><body><main><p>lorem ipsum dolor sit amet consectetur adipiscing elit</p></main></body></html>`,
		},
		{
			"https://example.org/second",
			`<html><body><main><p>Harbor beacon marks the northern pier.</p></main></body></html>`,
		},
		{"https://example.org/first", `<html><body></body></html>`},
	}
	batches := make([]yagocrawlcontract.IngestBatch, 0, len(fixtures))
	for _, fixture := range fixtures {
		if _, err := url.ParseRequestURI(fixture.url); err != nil {
			t.Fatal(err)
		}
		frontier := newRecordingFrontier()
		emitter := &qualityFixtureEmitter{}
		worker := pipeline.NewPipeline(
			frontier,
			qualityFixtureSource{body: fixture.body},
			pageindex.NewIndexBuilder(),
			emitter,
		)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { worker.RunWorkers(ctx, ctx, 1); close(done) }()
		frontier.jobs <- crawljob.CrawlJob{URL: fixture.url, Index: true, ProfileHandle: "fixture"}
		outcome := <-frontier.done
		cancel()
		<-done
		if outcome.outcome.Fetched != 1 || outcome.outcome.Indexed != 1 ||
			len(emitter.batches) != 1 {
			t.Fatalf("crawler outcome = %+v, batches = %d", outcome, len(emitter.batches))
		}
		if emitter.batches[0].Document.ExtractedText == "" &&
			fixture.url != "https://example.org/first" {
			t.Fatal("crawler extracted no text")
		}
		batches = append(batches, emitter.batches[0])
	}
	data, err := json.Marshal(batches)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(fmt.Errorf("write fixture: %w", err))
	}
}

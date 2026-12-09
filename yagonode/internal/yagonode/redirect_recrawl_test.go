package yagonode

import (
	"context"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/crawlresults"
	"github.com/D4rk4/yago/yagonode/internal/rwi"
	"github.com/D4rk4/yago/yagonode/internal/urlmeta"
)

type redirectArtifactURLs struct {
	rows []yagomodel.URIMetadataRow
}

func (r *redirectArtifactURLs) Receive(
	_ context.Context,
	rows []yagomodel.URIMetadataRow,
) (urlmeta.Receipt, error) {
	r.rows = append(r.rows, rows...)
	return urlmeta.Receipt{}, nil
}

type redirectArtifactPostings struct {
	rows []yagomodel.RWIPosting
}

func (r *redirectArtifactPostings) Receive(
	_ context.Context,
	rows []yagomodel.RWIPosting,
) (rwi.Receipt, error) {
	r.rows = append(r.rows, rows...)
	return rwi.Receipt{}, nil
}

type redirectTestStream struct {
	out chan crawlresults.IngestDelivery
}

func (s *redirectTestStream) Receive() <-chan crawlresults.IngestDelivery { return s.out }

func runRedirectConsumer(t *testing.T, consumer *crawlresults.IngestConsumer) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		consumer.Run(ctx)
		close(done)
	}()
	return func() {
		cancel()
		<-done
	}
}

func redirectSettlingDelivery(
	batch yagocrawlcontract.IngestBatch,
	settled chan<- string,
) crawlresults.IngestDelivery {
	report := func(outcome string) func(context.Context) error {
		return func(context.Context) error {
			settled <- outcome
			return nil
		}
	}
	return crawlresults.IngestDelivery{Batch: batch, Ack: report("ack"), Nak: report("nak")}
}

func awaitRedirectSettlement(t *testing.T, settled <-chan string) string {
	t.Helper()
	select {
	case outcome := <-settled:
		return outcome
	case <-time.After(2 * time.Second):
		t.Fatal("delivery did not settle")
		return ""
	}
}

func verifyRedirectSettlements(
	t *testing.T, consumer *crawlresults.IngestConsumer, settled <-chan string, total int,
) {
	t.Helper()
	stop := runRedirectConsumer(t, consumer)
	for range total {
		if got := awaitRedirectSettlement(t, settled); got != "ack" {
			stop()
			t.Fatalf("settlement = %q, want ack", got)
		}
	}
	stop()
}

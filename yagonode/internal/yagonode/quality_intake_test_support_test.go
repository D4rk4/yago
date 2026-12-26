package yagonode

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/boltvault"
	"github.com/D4rk4/yago/yagonode/internal/contentquality"
	"github.com/D4rk4/yago/yagonode/internal/crawlresults"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/rwi"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
	"github.com/D4rk4/yago/yagonode/internal/urlmeta"
)

type qualityIntakeStream struct {
	deliveries chan crawlresults.IngestDelivery
}

func (s *qualityIntakeStream) Receive() <-chan crawlresults.IngestDelivery {
	return s.deliveries
}

type qualityURLReceiver struct {
	rows []yagomodel.URIMetadataRow
}

func (r *qualityURLReceiver) Receive(
	_ context.Context, rows []yagomodel.URIMetadataRow,
) (urlmeta.Receipt, error) {
	r.rows = append(r.rows, rows...)
	return urlmeta.Receipt{}, nil
}

type qualityPostingReceiver struct {
	postings []yagomodel.RWIPosting
}

func (r *qualityPostingReceiver) Receive(
	_ context.Context, postings []yagomodel.RWIPosting,
) (rwi.Receipt, error) {
	r.postings = append(r.postings, postings...)
	return rwi.Receipt{}, nil
}

type qualityIntakeObserver struct {
	refusals  []string
	demotions []string
}

func (*qualityIntakeObserver) ObserveAbsorbed(int, int, int) {}
func (*qualityIntakeObserver) ObserveDeferred()              {}
func (*qualityIntakeObserver) ObserveRejected()              {}
func (*qualityIntakeObserver) ObserveLowQuality()            {}
func (*qualityIntakeObserver) ObserveScheduleFailure()       {}
func (o *qualityIntakeObserver) ObserveQualityRefusal(reason string) {
	o.refusals = append(o.refusals, reason)
}

func (o *qualityIntakeObserver) ObserveQualityDemotion(reason string) {
	o.demotions = append(o.demotions, reason)
}

type qualityIntakeNode struct {
	directory documentstore.DocumentDirectory
	receiver  documentstore.DocumentReceiver
	index     *searchindex.BleveDiskIndex
	stream    *qualityIntakeStream
	urls      *qualityURLReceiver
	postings  *qualityPostingReceiver
	observer  *qualityIntakeObserver
}

func openQualityIntakeNode(t *testing.T) *qualityIntakeNode {
	t.Helper()
	root := t.TempDir()
	storage, err := boltvault.Open(filepath.Join(root, "documents.db"), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	directory, receiver, err := documentstore.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	index, err := searchindex.NewBleveDiskIndex(
		t.Context(),
		filepath.Join(root, "bleve"),
		directory,
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	return &qualityIntakeNode{
		directory: directory,
		receiver:  receiver,
		index:     index,
		stream:    &qualityIntakeStream{deliveries: make(chan crawlresults.IngestDelivery, 4)},
		urls:      &qualityURLReceiver{},
		postings:  &qualityPostingReceiver{},
		observer:  &qualityIntakeObserver{},
	}
}

func (n *qualityIntakeNode) start(t *testing.T, receiver documentstore.DocumentReceiver) {
	t.Helper()
	consumer := crawlresults.NewIngestConsumerWithIndex(
		n.stream,
		receiver,
		n.index,
		n.urls,
		n.postings,
	)
	consumer.GateQuality(contentquality.RejectionRule)
	consumer.Observe(n.observer)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { consumer.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

func (n *qualityIntakeNode) submit(t *testing.T, batch yagocrawlcontract.IngestBatch) string {
	t.Helper()
	outcome := make(chan string, 1)
	n.stream.deliveries <- crawlresults.IngestDelivery{
		Batch:  batch,
		Ack:    func(context.Context) error { outcome <- "admitted"; return nil },
		Nak:    func(context.Context) error { outcome <- "deferred"; return nil },
		Reject: func(_ context.Context, rule string) error { outcome <- rule; return nil },
	}
	select {
	case result := <-outcome:
		return result
	case <-time.After(10 * time.Second):
		t.Fatal("intake did not settle")
		return ""
	}
}

func qualityPage(url, title, text string) yagocrawlcontract.IngestBatch {
	return yagocrawlcontract.IngestBatch{
		SourceURL: url,
		Document: yagocrawlcontract.DocumentIngest{
			NormalizedURL: url,
			Title:         title,
			ExtractedText: text,
			ContentType:   "text/html",
		},
	}
}

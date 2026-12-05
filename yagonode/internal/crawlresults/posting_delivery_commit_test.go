package crawlresults_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/crawlresults"
	"github.com/D4rk4/yago/yagonode/internal/rwi"
)

type gatedPostingReceiver struct {
	arrived   chan struct{}
	release   chan struct{}
	calls     atomic.Int32
	completed atomic.Bool
	failure   error
}

func (r *gatedPostingReceiver) Receive(
	ctx context.Context,
	_ []yagomodel.RWIPosting,
) (rwi.Receipt, error) {
	if r.calls.Add(1) != 3 {
		return rwi.Receipt{}, nil
	}
	close(r.arrived)
	select {
	case <-r.release:
	case <-ctx.Done():
		return rwi.Receipt{}, fmt.Errorf("receive posting chunk: %w", ctx.Err())
	}
	r.completed.Store(true)
	return rwi.Receipt{}, r.failure
}

func TestPostingDeliveriesSettleOnlyAfterReceiveReturns(t *testing.T) {
	for _, tc := range []struct {
		name    string
		failure error
		want    string
	}{
		{name: "committed", want: "ack"},
		{name: "refused", failure: errors.New("commit refused"), want: "nak"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testPostingDeliverySettlement(t, tc.failure, tc.want)
		})
	}
}

func testPostingDeliverySettlement(t *testing.T, failure error, want string) {
	t.Helper()
	postings := &gatedPostingReceiver{
		arrived: make(chan struct{}),
		release: make(chan struct{}),
		failure: failure,
	}
	stream := &fakeStream{out: make(chan crawlresults.IngestDelivery, 3)}
	consumer := crawlresults.NewIngestConsumer(stream, nil, &recordingURLReceiver{}, postings)
	settled := make(chan string, 3)
	var settlements atomic.Int32
	for _, url := range []string{"https://example.org/a", "https://example.org/b", "https://example.org/c"} {
		stream.out <- crawlresults.IngestDelivery{
			Batch: yagocrawlcontract.IngestBatch{
				SourceURL: url,
				Postings:  make([]yagomodel.RWIPosting, yagocrawlcontract.MaximumIngestPostings),
			},
			Ack: postingSettlement(&postings.completed, &settlements, settled, "ack"),
			Nak: postingSettlement(&postings.completed, &settlements, settled, "nak"),
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		consumer.Run(ctx)
		close(done)
	}()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("consumer did not stop")
		}
	}()
	select {
	case <-postings.arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("last posting chunk did not start")
	}
	if got := settlements.Load(); got != 0 {
		t.Fatalf("settlements before last chunk = %d", got)
	}
	close(postings.release)
	for range 3 {
		if got := awaitSettlement(t, settled); got != want {
			t.Fatalf("settlement = %q, want %q", got, want)
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("consumer did not stop")
	}
	if got := settlements.Load(); got != 3 {
		t.Fatalf("settlements = %d, want 3", got)
	}
	if got := postings.calls.Load(); got != 3 {
		t.Fatalf("posting chunks = %d, want 3", got)
	}
}

func postingSettlement(
	completed *atomic.Bool,
	settlements *atomic.Int32,
	settled chan<- string,
	outcome string,
) func(context.Context) error {
	return func(context.Context) error {
		settlements.Add(1)
		result := outcome
		if !completed.Load() {
			result = "early " + outcome
		}
		select {
		case settled <- result:
		default:
		}
		return nil
	}
}

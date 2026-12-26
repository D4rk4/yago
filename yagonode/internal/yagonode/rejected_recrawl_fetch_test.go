package yagonode

import (
	"context"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/crawlresults"
)

func TestRejectedRecrawlLengthensTheStoredInterval(t *testing.T) {
	conditional, _ := boundConditionalRecrawl(t, scriptedDocumentDirectory{})
	if err := conditional.frontier.RecordProfile(t.Context(), yagocrawlcontract.CrawlProfile{
		Handle: "handle-a", RecrawlIfOlder: time.Hour,
	}, yagocrawlcontract.CrawlOrderPriorityNormal); err != nil {
		t.Fatal(err)
	}
	stream := &redirectTestStream{out: make(chan crawlresults.IngestDelivery, 1)}
	consumer := crawlresults.NewIngestConsumer(
		stream, nil, documentLineageTestURLReceiver{}, documentLineageTestPostingReceiver{},
	)
	consumer.RecordFetches(newValidatedRecrawlFetchRecorder(conditional))
	consumer.GateQuality(func(string) string { return "too-few-words" })
	go consumer.Run(t.Context())

	at := conditionalBase.Add(time.Hour)
	refused := make(chan string, 1)
	stream.out <- crawlresults.IngestDelivery{
		Batch: yagocrawlcontract.IngestBatch{
			SourceURL: conditionalPageURL, ProfileHandle: "handle-a",
			ObservationID: "observation", ObservedAt: at,
			Document: yagocrawlcontract.DocumentIngest{
				NormalizedURL: conditionalPageURL, ExtractedText: "short", FetchedAt: at,
			},
		},
		Reject: func(_ context.Context, rule string) error { refused <- rule; return nil },
	}
	if rule := <-refused; rule != "too-few-words" {
		t.Fatalf("rule = %q", rule)
	}
	for _, claim := range []struct {
		after time.Duration
		due   int
	}{{90*time.Minute - time.Second, 0}, {90 * time.Minute, 1}} {
		due, err := conditional.frontier.ClaimDue(t.Context(), at.Add(claim.after), 10)
		if err != nil || len(due) != claim.due {
			t.Fatalf("due after %v = %+v, error = %v", claim.after, due, err)
		}
	}
}

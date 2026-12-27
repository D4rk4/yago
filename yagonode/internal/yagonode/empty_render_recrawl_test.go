package yagonode

import (
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/contentquality"
)

func TestEmptyRenderPreservesTextAndAdvancesRecrawl(t *testing.T) {
	node := openBoundConditionalNode(t)
	node.ingest.consumer.GateQuality(contentquality.RejectionRule)
	at := conditionalBase.Add(time.Hour)
	empty := fullConditionalPage(t, at, "", nil)
	if outcome := node.submit(t, empty); outcome != "reject" {
		t.Fatalf("empty render settlement = %q, want reject", outcome)
	}
	if got := node.pageState(t).document.ExtractedText; got != "first text" {
		t.Fatalf("stored text = %q", got)
	}
	if requests := node.dueRequests(t, at.Add(90*time.Minute-time.Second)); len(requests) != 0 {
		t.Fatalf("requests before learned interval = %+v", requests)
	}
	fetch := soleConditionalFetch(t, node.dueRequests(t, at.Add(90*time.Minute)))
	if fetch != nil {
		t.Fatalf("fetch after refused render = %+v, want unconditional fetch", fetch)
	}
	if outcome := node.submit(t, yagocrawlcontract.IngestBatch{
		SourceURL: conditionalPageURL, Removed: true,
		ObservationID: "removed", ObservedAt: at.Add(2 * time.Hour),
	}); outcome != "ack" {
		t.Fatalf("removal settlement = %q, want ack", outcome)
	}
	if _, found, err := node.storage.documentDirectory.Document(
		t.Context(),
		conditionalPageURL,
	); err != nil ||
		found {
		t.Fatalf("document after removal found = %t, error = %v", found, err)
	}
}

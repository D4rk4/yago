package yagonode

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/crawlresults"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

type failedQualityReceiver struct{}

func (failedQualityReceiver) Receive(
	context.Context, []documentstore.Document,
) (documentstore.Receipt, error) {
	return documentstore.Receipt{}, errors.New("test storage failure")
}

type qualitySettlement struct{ page, result string }

func groupedQualityDelivery(
	batch yagocrawlcontract.IngestBatch, outcomes chan<- qualitySettlement,
) crawlresults.IngestDelivery {
	return crawlresults.IngestDelivery{
		Batch: batch,
		Ack:   func(context.Context) error { outcomes <- qualitySettlement{batch.ObservationID, "ack"}; return nil },
		Nak:   func(context.Context) error { outcomes <- qualitySettlement{batch.ObservationID, "nak"}; return nil },
		Reject: func(_ context.Context, rule string) error {
			outcomes <- qualitySettlement{batch.ObservationID, "reject:" + rule}
			return nil
		},
	}
}

func groupedQualityBatches() (yagocrawlcontract.IngestBatch, yagocrawlcontract.IngestBatch) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	full := qualityPage("https://example.org/group", "Full page", "The sensor records pressure.")
	full.ObservationID, full.ObservedAt = "full", at
	full.Metadata = []yagomodel.URIMetadataRow{{Properties: map[string]string{"version": "full"}}}
	full.Postings = []yagomodel.RWIPosting{{WordHash: yagomodel.WordHash("full")}}
	empty := qualityPage(full.SourceURL, "Empty render", "")
	empty.ObservationID, empty.ObservedAt = "empty", at.Add(time.Hour)
	empty.Metadata = []yagomodel.URIMetadataRow{{Properties: map[string]string{"version": "empty"}}}
	empty.Postings = []yagomodel.RWIPosting{{WordHash: yagomodel.WordHash("empty")}}
	return full, empty
}

func TestGroupedEmptyRenderKeepsFullDelivery(t *testing.T) {
	for _, tc := range []struct {
		name       string
		emptyFirst bool
		failStore  bool
	}{
		{"full first", false, false},
		{"empty first", true, false},
		{"full first, storage failure", false, true},
		{"empty first, storage failure", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := openQualityIntakeNode(t)
			full, empty := groupedQualityBatches()
			outcomes := make(chan qualitySettlement, 4)
			if tc.emptyFirst {
				node.stream.deliveries <- groupedQualityDelivery(empty, outcomes)
				node.stream.deliveries <- groupedQualityDelivery(full, outcomes)
			} else {
				node.stream.deliveries <- groupedQualityDelivery(full, outcomes)
				node.stream.deliveries <- groupedQualityDelivery(empty, outcomes)
			}
			receiver := node.receiver
			if tc.failStore {
				receiver = failedQualityReceiver{}
			}
			node.start(t, receiver)
			assertGroupedQualitySettlements(t, outcomes, tc.failStore)
			if tc.failStore {
				if len(node.observer.refusals) != 0 {
					t.Fatalf("refusals after storage failure = %v", node.observer.refusals)
				}
				return
			}
			assertGroupedQualityArtifacts(t, node, full)
		})
	}
}

func assertGroupedQualitySettlements(
	t *testing.T,
	outcomes <-chan qualitySettlement,
	failStore bool,
) {
	t.Helper()
	got := make(map[string][]string)
	for range 2 {
		select {
		case outcome := <-outcomes:
			got[outcome.page] = append(got[outcome.page], outcome.result)
		case <-time.After(10 * time.Second):
			t.Fatal("timed out waiting for grouped settlements")
		}
	}
	want := map[string][]string{"full": {"ack"}, "empty": {"reject:empty"}}
	if failStore {
		want = map[string][]string{"full": {"nak"}, "empty": {"nak"}}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("settlements = %v, want %v", got, want)
	}
}

func assertGroupedQualityArtifacts(
	t *testing.T,
	node *qualityIntakeNode,
	full yagocrawlcontract.IngestBatch,
) {
	t.Helper()
	document, found, err := node.directory.Document(t.Context(), full.SourceURL)
	if err != nil || !found || document.ExtractedText != full.Document.ExtractedText {
		t.Fatalf("stored document = %#v, found = %t, error = %v", document, found, err)
	}
	if len(node.urls.rows) != 1 || node.urls.rows[0].Properties["version"] != "full" ||
		len(
			node.postings.postings,
		) != 1 || node.postings.postings[0].WordHash != yagomodel.WordHash("full") {
		t.Fatalf("metadata = %#v, postings = %#v", node.urls.rows, node.postings.postings)
	}
	if !reflect.DeepEqual(node.observer.refusals, []string{"empty"}) {
		t.Fatalf("refusals = %v, want one empty refusal", node.observer.refusals)
	}
}

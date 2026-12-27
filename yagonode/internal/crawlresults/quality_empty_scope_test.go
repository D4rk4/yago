package crawlresults

import (
	"context"
	"testing"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

type writeOnlyQualityReceiver struct{}

func (writeOnlyQualityReceiver) Receive(
	context.Context,
	[]documentstore.Document,
) (documentstore.Receipt, error) {
	return documentstore.Receipt{}, nil
}

func TestMetadataOnlyPageWithoutDocumentLookupIsRefused(t *testing.T) {
	consumer := &IngestConsumer{documents: writeOnlyQualityReceiver{}}
	outcome := ""
	delivery := IngestDelivery{
		emptyPage: true,
		Batch:     yagocrawlcontract.IngestBatch{SourceURL: "https://example.org/page"},
		Ack:       func(context.Context) error { outcome = "ack"; return nil },
		Nak:       func(context.Context) error { outcome = "nak"; return nil },
		Reject:    func(_ context.Context, rule string) error { outcome = rule; return nil },
	}
	kept := consumer.preserveTextOnEmptyPage(t.Context(), []IngestDelivery{delivery})
	if len(kept) != 0 || outcome != "empty" {
		t.Fatalf("kept = %d, outcome = %q, want empty refusal", len(kept), outcome)
	}
}

func TestQualityGateChecksEmptyPagesButNotControlBatches(t *testing.T) {
	page := yagocrawlcontract.DocumentIngest{
		NormalizedURL: "https://example.org/page",
		ContentType:   "text/html",
	}
	for _, tc := range []struct {
		name      string
		batch     yagocrawlcontract.IngestBatch
		wantCalls int
	}{
		{"empty page", yagocrawlcontract.IngestBatch{Document: page}, 1},
		{"metadata only", yagocrawlcontract.IngestBatch{}, 0},
		{"removal", yagocrawlcontract.IngestBatch{Removed: true, Document: page}, 0},
		{"not modified", yagocrawlcontract.IngestBatch{NotModified: &yagocrawlcontract.NotModifiedObservation{}, Document: page}, 0},
		{"non-web document", yagocrawlcontract.IngestBatch{Document: yagocrawlcontract.DocumentIngest{NormalizedURL: "https://example.org/page.pdf", ContentType: "application/pdf"}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			consumer := &IngestConsumer{quality: func(string) string { calls++; return "empty" }}
			rule := consumer.qualityRejectionRule(tc.batch)
			if calls != tc.wantCalls {
				t.Fatalf("gate calls = %d, want %d", calls, tc.wantCalls)
			}
			if (rule != "") != (tc.wantCalls == 1) {
				t.Fatalf("rule = %q, calls = %d", rule, calls)
			}
		})
	}
}

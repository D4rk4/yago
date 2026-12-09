package crawlresults

import (
	"context"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
)

func TestNotModifiedCarriesOnlyTheMatchingLeaseInterval(t *testing.T) {
	for _, test := range []struct {
		name    string
		profile *yagocrawlcontract.CrawlProfile
		want    *time.Duration
	}{
		{name: "missing profile"},
		{name: "different profile", profile: &yagocrawlcontract.CrawlProfile{Handle: "other"}},
		{name: "matching profile", profile: &yagocrawlcontract.CrawlProfile{Handle: "profile", RecrawlIfOlder: time.Hour}, want: durationPointer(time.Hour)},
		{name: "disabled profile", profile: &yagocrawlcontract.CrawlProfile{Handle: "profile"}, want: durationPointer(0)},
	} {
		t.Run(test.name, func(t *testing.T) {
			recorder := &capturedConditionalObservation{}
			consumer := &IngestConsumer{conditional: recorder}
			batch := yagocrawlcontract.IngestBatch{
				SourceURL: "https://example.test/page", ProfileHandle: "profile",
				NotModified: &yagocrawlcontract.NotModifiedObservation{},
			}
			consumer.recordNotModified(t.Context(), IngestDelivery{
				Batch: batch, CrawlProfile: test.profile,
				Ack: func(context.Context) error { return nil },
			})
			got := recorder.notModified.ProfileInterval
			if (got == nil) != (test.want == nil) || (got != nil && *got != *test.want) {
				t.Fatalf("profile interval = %v, want %v", got, test.want)
			}
			if got != nil {
				*got = 42
				if test.profile.RecrawlIfOlder == 42 {
					t.Fatal("recorder changed the live profile")
				}
			}
		})
	}
}

func durationPointer(value time.Duration) *time.Duration { return &value }

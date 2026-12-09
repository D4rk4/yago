package yagonode

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/crawlresults"
)

type conditionalRetryAdmission struct {
	refused bool
}

func (a *conditionalRetryAdmission) CheckGrowth() error {
	if a.refused {
		return errors.New("test storage pressure")
	}
	return nil
}

func TestGroupedNotModifiedKeepsFastPathAcrossFullFetchRetry(t *testing.T) {
	for _, refused := range []bool{false, true} {
		for _, notModifiedFirst := range []bool{false, true} {
			name := fmt.Sprintf("refused=%t/notModifiedFirst=%t", refused, notModifiedFirst)
			t.Run(name, func(t *testing.T) {
				verifyGroupedConditionalRetry(t, refused, notModifiedFirst)
			})
		}
	}
}

func verifyGroupedConditionalRetry(t *testing.T, refused, notModifiedFirst bool) {
	t.Helper()
	group := openGroupedConditionalRecrawl(t)
	admission := &conditionalRetryAdmission{refused: refused}
	group.consumer.AdmitGrowth(admission)
	settled := make(chan string, 2)
	full, notModified := groupedRetryDeliveries(group, false, settled)
	if notModifiedFirst {
		group.stream.out <- notModified
		group.stream.out <- full
	} else {
		group.stream.out <- full
		group.stream.out <- notModified
	}
	stop := runRedirectConsumer(t, group.consumer)
	outcomes := map[string]int{}
	for range 2 {
		outcomes[awaitRedirectSettlement(t, settled)]++
	}
	stop()
	wantFull := "ack"
	if refused {
		wantFull = "nak"
	}
	if outcomes[wantFull] != 1 || outcomes["recorded"] != 1 {
		t.Fatalf("group settlements = %v", outcomes)
	}
	if refused {
		admission.refused = false
		group.stream.out <- full
		assertConditionalRetrySettlement(t, group.consumer, settled, "ack")
	}
	assertConditionalRetryState(t, group, notModified, settled)
}

func groupedRetryDeliveries(
	group groupedConditionalRecrawl,
	disabled bool,
	settled chan string,
) (crawlresults.IngestDelivery, crawlresults.IngestDelivery) {
	full := runtimeRedirectBatch(
		"https://example.test/requested",
		"first",
		conditionalBase.Add(time.Hour),
	)
	full.ObservationID = "older-full"
	full.ProfileHandle = group.profile.Handle
	full.ResponseValidators = firstValidators()
	fullDelivery := redirectSettlingDelivery(full, settled)
	fullDelivery.CrawlProfile = &group.profile
	profile := group.profile
	if disabled {
		profile.RecrawlIfOlder = 0
	}
	notModified := groupedNotModifiedDelivery(group.revision, group.profile.Handle, settled)
	notModified.Batch.ObservedAt = full.ObservedAt.Add(time.Second)
	notModified.Batch.ResponseValidators = &yagocrawlcontract.HTTPValidators{ETag: `"newer"`}
	notModified.CrawlProfile = &profile
	return fullDelivery, notModified
}

func assertConditionalRetrySettlement(
	t *testing.T,
	consumer *crawlresults.IngestConsumer,
	settled <-chan string,
	want string,
) {
	t.Helper()
	stop := runRedirectConsumer(t, consumer)
	outcome := awaitRedirectSettlement(t, settled)
	stop()
	if outcome != want {
		t.Fatalf("settlement = %q, want %q", outcome, want)
	}
}

func assertConditionalRetryState(
	t *testing.T,
	group groupedConditionalRecrawl,
	notModified crawlresults.IngestDelivery,
	settled chan string,
) {
	t.Helper()
	const source = "https://example.test/requested"
	binding, found, err := group.frontier.ValidatorBinding(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	if !found || !binding.Revision.Matches(group.revision) ||
		!binding.ObservedAt.Equal(
			notModified.Batch.ObservedAt,
		) || binding.Validators.ETag != `"newer"` {
		t.Fatalf(
			"binding = %+v, present = %t, want newer validators and observation",
			binding,
			found,
		)
	}
	group.stream.out <- notModified
	assertConditionalRetrySettlement(t, group.consumer, settled, "recorded")
	deadline := notModified.Batch.ObservedAt.Add(90 * time.Minute)
	for _, check := range []struct {
		at   time.Time
		want int
	}{
		{deadline.Add(-time.Nanosecond), 0},
		{deadline, 1},
		{deadline.Add(90*time.Minute - time.Nanosecond), 0},
		{deadline.Add(90 * time.Minute), 1},
	} {
		due, err := group.frontier.ClaimDue(t.Context(), check.at, 10)
		if err != nil || len(due) != check.want ||
			(len(due) == 1 && (due[0].URL != source || due[0].ProfileHandle != group.profile.Handle)) {
			t.Fatalf("due at %v = %+v, error = %v, want %d", check.at, due, err, check.want)
		}
	}
}

package yagonode

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/crawlresults"
)

func TestAdaptiveRecrawlResetsWhenRedirectTargetChanges(t *testing.T) {
	const source = "https://example.test/requested"
	const firstTarget = "https://example.test/first-target"
	const secondTarget = "https://example.test/second-target"
	at := conditionalBase
	node := openConditionalRecrawlNode(t, filepath.Join(t.TempDir(), "node.db"), time.Hour)

	first := runtimeRedirectBatch(firstTarget, "first-target", at)
	first.RedirectSourceURL = source
	second := runtimeRedirectBatch(secondTarget, "second-target", at.Add(time.Hour))
	for _, batch := range []yagocrawlcontract.IngestBatch{first, second} {
		if outcome := node.submit(t, batch); outcome != "ack" {
			t.Fatalf("initial settlement = %q", outcome)
		}
	}
	redirect := second
	redirect.ObservationID = "second-target-again"
	redirect.ObservedAt = at.Add(2 * time.Hour)
	redirect.Document.FetchedAt = redirect.ObservedAt
	redirect.RedirectSourceURL = source
	if outcome := node.submit(t, redirect); outcome != "ack" {
		t.Fatalf("redirect settlement = %q", outcome)
	}
	stored, found, err := node.storage.documentDirectory.Document(t.Context(), secondTarget)
	if err != nil || !found || !stored.FetchedAt.Equal(second.Document.FetchedAt) {
		t.Fatalf("stored target = %+v, present = %v, error = %v", stored, found, err)
	}
	for _, check := range []struct {
		when time.Time
		want bool
	}{
		{redirect.ObservedAt.Add(time.Hour - time.Nanosecond), false},
		{redirect.ObservedAt.Add(time.Hour), true},
	} {
		due, err := node.ingest.frontier.ClaimDue(t.Context(), check.when, 10)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, item := range due {
			found = found || item.URL == source
		}
		if found != check.want {
			t.Fatalf(
				"source due = %v at %v, want %v; due = %+v",
				found, check.when, check.want, due,
			)
		}
	}
}

func TestAdaptiveRecrawlResetsWhenTitleChangesWithSameBody(t *testing.T) {
	node := openConditionalRecrawlNode(t, filepath.Join(t.TempDir(), "node.db"), time.Hour)
	first := fullConditionalPage(t, conditionalBase, "same body", firstValidators())
	second := fullConditionalPage(t, conditionalBase.Add(time.Hour), "same body", firstValidators())
	for _, page := range []yagocrawlcontract.IngestBatch{first, second} {
		if outcome := node.submit(t, page); outcome != "ack" {
			t.Fatalf("unchanged settlement = %q", outcome)
		}
	}
	if requests := node.dueRequests(t, second.ObservedAt.Add(time.Hour)); len(requests) != 0 {
		t.Fatalf("unchanged page did not stretch: %+v", requests)
	}
	changed := fullConditionalPage(
		t,
		conditionalBase.Add(3*time.Hour),
		"same body",
		firstValidators(),
	)
	changed.Document.Title = "A different title"
	if changed.Document.ContentHash != first.Document.ContentHash {
		t.Fatal("test changed the content hash")
	}
	if outcome := node.submit(t, changed); outcome != "ack" {
		t.Fatalf("changed title settlement = %q", outcome)
	}
	if requests := node.dueRequests(
		t,
		changed.ObservedAt.Add(time.Hour-time.Nanosecond),
	); len(
		requests,
	) != 0 {
		t.Fatalf("page due before base interval: %+v", requests)
	}
	if fetch := soleConditionalFetch(
		t,
		node.dueRequests(t, changed.ObservedAt.Add(time.Hour)),
	); fetch == nil {
		t.Fatal("changed title did not reset the interval")
	}
}

func TestAdaptiveRecrawlUsesLiveLeaseForNotModified(t *testing.T) {
	node := openBoundConditionalNode(t)
	conditional := node.ingest.conditional
	revision := firstRevision()
	observed := conditionalBase.Add(time.Hour)
	interval := 2 * time.Hour
	observation := crawlresults.NotModifiedObservation{
		SourceURL: conditionalPageURL, ProfileHandle: node.profile.Handle,
		ObservedAt: observed, Revision: revision, ProfileInterval: &interval,
	}
	recorded, err := conditional.RecordNotModifiedObservation(t.Context(), observation)
	if err != nil || !recorded {
		t.Fatalf("recorded = %v, error = %v", recorded, err)
	}
	if requests := node.dueRequests(t, observed.Add(2*time.Hour-time.Second)); len(requests) != 0 {
		t.Fatalf("early requests = %+v", requests)
	}
	if fetch := soleConditionalFetch(
		t,
		node.dueRequests(t, observed.Add(2*time.Hour)),
	); fetch == nil {
		t.Fatal("learned interval lost the conditional fetch")
	}
}

func TestAdaptiveRecrawlUsesLeaseIntervalThroughIngest(t *testing.T) {
	node := openConditionalRecrawlNode(t, filepath.Join(t.TempDir(), "node.db"), time.Hour)
	if outcome := node.submit(
		t,
		fullConditionalPage(t, conditionalBase, "first text", firstValidators()),
	); outcome != "ack" {
		t.Fatalf("first settlement = %q", outcome)
	}
	observed := conditionalBase.Add(time.Hour)
	batch := notModifiedConditionalPage(firstRevision(), observed, "conditional-observed")
	batch.ProfileHandle = node.profile.Handle
	outcomes := make(chan string, 1)
	node.deliveries <- crawlresults.IngestDelivery{
		Batch: batch, CrawlProfile: &yagocrawlcontract.CrawlProfile{
			Handle: node.profile.Handle, RecrawlIfOlder: 2 * time.Hour,
		},
		Ack:                    func(context.Context) error { outcomes <- "ack"; return nil },
		AckRecordedNotModified: func(context.Context) error { outcomes <- "recorded"; return nil },
		Nak:                    func(context.Context) error { outcomes <- "nak"; return nil },
	}
	if outcome := <-outcomes; outcome != "recorded" {
		t.Fatalf("not-modified settlement = %q", outcome)
	}
	if requests := node.dueRequests(t, observed.Add(2*time.Hour-time.Second)); len(requests) != 0 {
		t.Fatalf("early requests = %+v", requests)
	}
	if fetch := soleConditionalFetch(
		t,
		node.dueRequests(t, observed.Add(2*time.Hour)),
	); fetch == nil {
		t.Fatal("learned interval lost the conditional fetch")
	}
}

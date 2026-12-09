package main

import (
	"context"
	"crypto/sha256"
	"path/filepath"
	"testing"
	"time"

	"github.com/D4rk4/yago/yago-crawler/internal/frontier"
	"github.com/D4rk4/yago/yago-crawler/internal/frontiercheckpoint"
	"github.com/D4rk4/yago/yago-crawler/internal/ingest"
	"github.com/D4rk4/yago/yagocrawlcontract"
)

func TestConditionalObservationFollowsRetainedBeforeFallback(t *testing.T) {
	checkpoint, err := frontiercheckpoint.Open(filepath.Join(t.TempDir(), "frontier.db"))
	if err != nil {
		t.Fatalf("open checkpoint: %v", err)
	}
	t.Cleanup(func() { _ = checkpoint.Close() })
	profile := yagocrawlcontract.NewCrawlProfile(yagocrawlcontract.CrawlProfile{
		Scope: yagocrawlcontract.ScopeDomain, URLMustMatch: yagocrawlcontract.MatchAll,
		MaxPagesPerHost: yagocrawlcontract.UnlimitedPagesPerHost,
	})
	provenance := []byte("conditional-recovery")
	identity := sha256.Sum256([]byte("conditional-order"))
	if err := checkpoint.Begin(t.Context(), provenance, identity[:],
		yagocrawlcontract.CrawlOrderPriorityNormal); err != nil {
		t.Fatalf("begin checkpoint: %v", err)
	}
	retainedAt := time.Now().Add(time.Hour).UTC()
	page := frontiercheckpoint.Page{
		URL: "https://example.org/a", Host: "example.org", ProfileHandle: profile.Handle,
		ObservationID: "retained", ObservedAt: retainedAt, Index: true,
	}
	if admitted, err := checkpoint.Admit(
		t.Context(),
		provenance,
		[]frontiercheckpoint.Page{page},
	); err != nil ||
		admitted != 1 {
		t.Fatalf("admit page = %d, %v", admitted, err)
	}
	if err := checkpoint.FinishSeeding(
		t.Context(),
		provenance,
		yagocrawlcontract.CrawlRunTally{},
	); err != nil {
		t.Fatalf("finish seeding: %v", err)
	}
	crawlFrontier := frontier.NewFrontier(1, nil, frontier.WithCheckpoint(checkpoint))
	order := yagocrawlcontract.CrawlOrder{
		Provenance: provenance, Profile: profile,
		Requests: []yagocrawlcontract.CrawlRequest{{URL: page.URL, ProfileHandle: profile.Handle}},
	}
	settled := startObservationOrder(t, crawlFrontier, order, identity[:])
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	job, ok := crawlFrontier.Take(ctx)
	if !ok || job.URL != page.URL || job.LeaseID != "lease" {
		t.Fatalf("recovered job = %+v, returned = %t", job, ok)
	}
	if job.ObservationID == "" || job.ObservationID == page.ObservationID ||
		!job.ObservedAt.Equal(retainedAt.Add(2*time.Nanosecond)) {
		t.Fatalf("fallback observation = %q at %v, retained = %q at %v",
			job.ObservationID, job.ObservedAt, page.ObservationID, retainedAt)
	}
	notModified := ingest.NewNotModifiedBatch(
		yagocrawlcontract.NotModifiedObservation{},
		ingest.Envelope{
			SourceURL: job.URL, ObservationID: job.ObservationID, ObservedAt: job.ObservedAt,
		},
	)
	if notModified.ObservationID == "" || notModified.ObservationID == job.ObservationID ||
		!notModified.ObservedAt.After(
			retainedAt,
		) || !notModified.ObservedAt.Before(job.ObservedAt) {
		t.Fatalf(
			"conditional observation = %q at %v, retained = %v, fallback = %q at %v",
			notModified.ObservationID,
			notModified.ObservedAt,
			retainedAt,
			job.ObservationID,
			job.ObservedAt,
		)
	}
	crawlFrontier.Done(job, yagocrawlcontract.CrawlRunTally{})
	select {
	case disposition := <-settled:
		if disposition != "ack" {
			t.Fatalf("recovered run settlement = %s, want ack", disposition)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("recovered run did not settle")
	}
}

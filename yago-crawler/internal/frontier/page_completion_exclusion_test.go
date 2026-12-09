package frontier_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/D4rk4/yago/yago-crawler/internal/frontier"
	"github.com/D4rk4/yago/yago-crawler/internal/frontiercheckpoint"
	"github.com/D4rk4/yago/yagocrawlcontract"
)

type heldPageCompletion struct {
	crawlFrontier *frontier.Frontier
	checkpoint    *delayedCompletionCheckpoint
	provenance    []byte
	completed     chan struct{}
	finished      chan bool
}

func holdPageCompletion(t *testing.T, name string, pageURLs ...string) heldPageCompletion {
	t.Helper()
	stored, err := frontiercheckpoint.Open(filepath.Join(t.TempDir(), "frontier-v1.db"))
	if err != nil {
		t.Fatalf("open checkpoint: %v", err)
	}
	t.Cleanup(func() { _ = stored.Close() })
	held := heldPageCompletion{
		checkpoint: &delayedCompletionCheckpoint{
			Checkpoint: stored,
			committed:  make(chan struct{}),
			release:    make(chan struct{}),
		},
		provenance: []byte(name),
		completed:  make(chan struct{}),
		finished:   make(chan bool, 1),
	}
	held.crawlFrontier = frontier.NewFrontier(
		len(pageURLs),
		nil,
		frontier.WithCheckpoint(held.checkpoint),
	)
	profile := compiled(t, yagocrawlcontract.CrawlProfile{
		Scope:           yagocrawlcontract.ScopeDomain,
		URLMustMatch:    yagocrawlcontract.MatchAll,
		MaxPagesPerHost: yagocrawlcontract.UnlimitedPagesPerHost,
	})
	held.crawlFrontier.SeedRunWithPriority(
		context.Background(),
		frontier.CrawlRunSeed{
			Requests:      requestsFor(profile.Profile.Handle, pageURLs...),
			Provenance:    held.provenance,
			OrderIdentity: []byte(name + "-identity"),
			LeaseID:       "old-lease",
		},
		profile,
		func(succeeded bool) { held.finished <- succeeded },
	)
	job := receiveJob(t, held.crawlFrontier)
	go func() {
		held.crawlFrontier.Done(job, successfulPageOutcome())
		close(held.completed)
	}()
	select {
	case <-held.checkpoint.committed:
	case <-time.After(time.Second):
		t.Fatal("page completion did not commit")
	}

	return held
}

func (held heldPageCompletion) release(t *testing.T) {
	t.Helper()
	close(held.checkpoint.release)
	expectReturn(t, held.completed, "page completion")
}

func expectBlocked(t *testing.T, done <-chan struct{}, operation string) {
	t.Helper()
	select {
	case <-done:
		t.Fatalf("%s bypassed page completion durability", operation)
	case <-time.After(20 * time.Millisecond):
	}
}

func expectReturn(t *testing.T, done <-chan struct{}, operation string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatalf("%s did not return", operation)
	}
}

func TestFinalPageCompletionSerializesLateCancellation(t *testing.T) {
	held := holdPageCompletion(t, "final-page-cancel", "https://example.com/final")
	cancelled := make(chan struct{})
	go func() {
		held.crawlFrontier.Cancel(held.provenance)
		close(cancelled)
	}()
	expectBlocked(t, cancelled, "late cancellation")
	held.release(t)
	expectReturn(t, cancelled, "late cancellation")
	if !held.crawlFrontier.WasCancelled(held.provenance) {
		t.Fatal("late cancellation did not mark the run cancelled")
	}
	if err := held.crawlFrontier.CheckpointFailure(); err != nil {
		t.Fatalf("late cancellation checkpoint failure: %v", err)
	}
}

func TestPageCompletionSerializesLateLeaseRebind(t *testing.T) {
	held := holdPageCompletion(
		t,
		"page-completion-rebind",
		"https://example.com/completing",
		"https://example.com/queued",
	)
	rebound := make(chan frontier.RunLeaseRebindResult, 1)
	returned := make(chan struct{})
	go func() {
		rebound <- held.crawlFrontier.RebindRunLease(held.provenance, "old-lease", "new-lease")
		close(returned)
	}()
	expectBlocked(t, returned, "late lease rebind")
	held.release(t)
	expectReturn(t, returned, "late lease rebind")
	if result := <-rebound; result != frontier.RunLeaseRebound {
		t.Fatalf("late lease rebind result = %d", result)
	}
	if err := held.crawlFrontier.CheckpointFailure(); err != nil {
		t.Fatalf("late lease rebind checkpoint failure: %v", err)
	}
}

func TestSuspensionDoesNotSettleRunBeforePageCompletionIsDurable(t *testing.T) {
	held := holdPageCompletion(
		t,
		"page-completion-suspension",
		"https://example.com/completing",
		"https://example.com/queued",
	)
	held.crawlFrontier.Suspend(held.provenance)
	if !held.crawlFrontier.WasSuspended(held.provenance) {
		t.Fatal("suspension was not recorded")
	}
	select {
	case <-held.finished:
		t.Fatal("run settled before its in-flight page completion was durable")
	case <-time.After(20 * time.Millisecond):
	}
	held.release(t)
	held.crawlFrontier.WaitForSettlements()
	select {
	case <-held.finished:
	default:
		t.Fatal("run did not settle after its page completion was durable")
	}
}

func TestFinalPageCompletionSettlesRunOnlyAfterItIsDurable(t *testing.T) {
	held := holdPageCompletion(t, "final-page-settlement", "https://example.com/final")
	held.crawlFrontier.WaitForSettlements()
	select {
	case <-held.finished:
		t.Fatal("run settled before its final page completion was durable")
	case <-time.After(20 * time.Millisecond):
	}
	held.release(t)
	held.crawlFrontier.WaitForSettlements()
	select {
	case succeeded := <-held.finished:
		if !succeeded {
			t.Fatal("run settled as failed after a durable final page completion")
		}
	default:
		t.Fatal("run did not settle after its final page completion was durable")
	}
}

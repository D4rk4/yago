package frontier_test

import (
	"context"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/D4rk4/yago/yago-crawler/internal/crawladmission"
	"github.com/D4rk4/yago/yago-crawler/internal/frontier"
	"github.com/D4rk4/yago/yago-crawler/internal/frontiercheckpoint"
	"github.com/D4rk4/yago/yagocrawlcontract"
)

type delayedControlCheckpoint struct {
	frontier.Checkpoint
	committed   chan struct{}
	release     chan struct{}
	completions atomic.Int64
}

func (checkpoint *delayedControlCheckpoint) UpdateControl(
	ctx context.Context,
	provenance []byte,
	update frontiercheckpoint.ControlUpdate,
) error {
	if err := checkpoint.Checkpoint.UpdateControl(ctx, provenance, update); err != nil {
		return fmt.Errorf("update delayed frontier control: %w", err)
	}
	close(checkpoint.committed)
	select {
	case <-checkpoint.release:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("wait for delayed control release: %w", ctx.Err())
	}
}

func (checkpoint *delayedControlCheckpoint) CompletePage(
	ctx context.Context,
	provenance []byte,
	pageURL string,
	completion frontiercheckpoint.PageCompletion,
) error {
	checkpoint.completions.Add(1)
	if err := checkpoint.Checkpoint.CompletePage(ctx, provenance, pageURL, completion); err != nil {
		return fmt.Errorf("complete frontier page behind control: %w", err)
	}

	return nil
}

func crashOrderRun(t *testing.T) (frontier.CrawlRunSeed, crawladmission.AdmissionProfile) {
	t.Helper()
	profile := compiled(t, yagocrawlcontract.CrawlProfile{
		Scope:           yagocrawlcontract.ScopeDomain,
		URLMustMatch:    yagocrawlcontract.MatchAll,
		MaxPagesPerHost: yagocrawlcontract.UnlimitedPagesPerHost,
	})

	return frontier.CrawlRunSeed{
		Requests: requestsFor(
			profile.Profile.Handle,
			"https://example.com/completing",
			"https://example.com/queued",
		),
		Provenance:    []byte("crash-order-run"),
		OrderIdentity: []byte("crash-order-identity"),
	}, profile
}

func inspectReopenedRun(
	t *testing.T,
	path string,
	seed frontier.CrawlRunSeed,
) frontiercheckpoint.RunState {
	t.Helper()
	reopened, err := frontiercheckpoint.Open(path)
	if err != nil {
		t.Fatalf("reopen checkpoint: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	state, err := reopened.Inspect(context.Background(), seed.Provenance, seed.OrderIdentity)
	if err != nil {
		t.Fatalf("inspect reopened run: %v", err)
	}

	return state
}

func TestCancellationAfterPageCompletionSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "frontier-v1.db")
	stored, err := frontiercheckpoint.Open(path)
	if err != nil {
		t.Fatalf("open checkpoint: %v", err)
	}
	checkpoint := &delayedCompletionCheckpoint{
		Checkpoint: stored,
		committed:  make(chan struct{}),
		release:    make(chan struct{}),
	}
	crawlFrontier := frontier.NewFrontier(2, nil, frontier.WithCheckpoint(checkpoint))
	seed, profile := crashOrderRun(t)
	crawlFrontier.SeedRunWithPriority(context.Background(), seed, profile, func(bool) {})
	job := receiveJob(t, crawlFrontier)
	completed := make(chan struct{})
	go func() {
		crawlFrontier.Done(job, yagocrawlcontract.CrawlRunTally{Fetched: 1})
		close(completed)
	}()
	select {
	case <-checkpoint.committed:
	case <-time.After(time.Second):
		t.Fatal("page completion did not commit")
	}
	cancelled := make(chan struct{})
	go func() {
		crawlFrontier.Cancel(seed.Provenance)
		close(cancelled)
	}()
	select {
	case <-cancelled:
		t.Fatal("cancellation overtook the page completion")
	case <-time.After(20 * time.Millisecond):
	}
	if updates := checkpoint.controlUpdates.Load(); updates != 0 {
		t.Fatalf("cancellation reached the checkpoint before completion durability: %d", updates)
	}
	close(checkpoint.release)
	<-completed
	<-cancelled
	if err := stored.Close(); err != nil {
		t.Fatalf("close checkpoint: %v", err)
	}
	state := inspectReopenedRun(t, path, seed)
	if !state.Control.Cancelled || state.Tally.Fetched != 1 {
		t.Fatalf(
			"restart kept cancelled = %t fetched = %d",
			state.Control.Cancelled,
			state.Tally.Fetched,
		)
	}
}

func TestPageCompletionAfterPauseSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "frontier-v1.db")
	stored, err := frontiercheckpoint.Open(path)
	if err != nil {
		t.Fatalf("open checkpoint: %v", err)
	}
	checkpoint := &delayedControlCheckpoint{
		Checkpoint: stored,
		committed:  make(chan struct{}),
		release:    make(chan struct{}),
	}
	crawlFrontier := frontier.NewFrontier(2, nil, frontier.WithCheckpoint(checkpoint))
	seed, profile := crashOrderRun(t)
	crawlFrontier.SeedRunWithPriority(context.Background(), seed, profile, func(bool) {})
	job := receiveJob(t, crawlFrontier)
	paused := make(chan struct{})
	go func() {
		crawlFrontier.Pause(seed.Provenance)
		close(paused)
	}()
	select {
	case <-checkpoint.committed:
	case <-time.After(time.Second):
		t.Fatal("pause did not commit")
	}
	completed := make(chan struct{})
	go func() {
		crawlFrontier.Done(job, yagocrawlcontract.CrawlRunTally{Fetched: 1})
		close(completed)
	}()
	select {
	case <-completed:
		t.Fatal("page completion overtook the pause")
	case <-time.After(20 * time.Millisecond):
	}
	if writes := checkpoint.completions.Load(); writes != 0 {
		t.Fatalf("page completion reached the checkpoint before pause durability: %d", writes)
	}
	close(checkpoint.release)
	<-paused
	<-completed
	if err := stored.Close(); err != nil {
		t.Fatalf("close checkpoint: %v", err)
	}
	state := inspectReopenedRun(t, path, seed)
	if !state.Control.Paused || state.Tally.Fetched != 1 {
		t.Fatalf("restart kept paused = %t fetched = %d", state.Control.Paused, state.Tally.Fetched)
	}
}

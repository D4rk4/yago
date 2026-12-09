package frontier

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/D4rk4/yago/yago-crawler/internal/frontiercheckpoint"
	"github.com/D4rk4/yago/yagocrawlcontract"
)

const completionGroupPatience = 2 * time.Second

var errCompletionGroupIncomplete = errors.New("page completions never overlapped")

type groupedCompletionCheckpoint struct {
	scriptedCheckpoint
	failures map[string]error
	expected int32
	arrived  atomic.Int32
	together chan struct{}
}

func (checkpoint *groupedCompletionCheckpoint) CompletePage(
	_ context.Context,
	_ []byte,
	pageURL string,
	_ frontiercheckpoint.PageCompletion,
) error {
	if checkpoint.arrived.Add(1) == checkpoint.expected {
		close(checkpoint.together)
	}
	select {
	case <-checkpoint.together:
	case <-time.After(completionGroupPatience):
		return errCompletionGroupIncomplete
	}

	return checkpoint.failures[pageURL]
}

func TestFailedPageCompletionsFailTheRunExactlyOnce(t *testing.T) {
	firstFailure := errors.New("first grouped completion failure")
	secondFailure := errors.New("second grouped completion failure")
	pageURLs := []string{
		"https://example.org/first",
		"https://example.org/second",
		"https://example.org/third",
	}
	tests := []struct {
		name          string
		failures      map[string]error
		wantSucceeded bool
		wantFailure   []error
	}{
		{
			name: "every completion fails",
			failures: map[string]error{
				pageURLs[0]: firstFailure,
				pageURLs[1]: secondFailure,
				pageURLs[2]: firstFailure,
			},
			wantFailure: []error{firstFailure, secondFailure},
		},
		{
			name:        "one completion fails",
			failures:    map[string]error{pageURLs[1]: secondFailure},
			wantFailure: []error{secondFailure},
		},
		{
			name:          "no completion fails",
			failures:      map[string]error{},
			wantSucceeded: true,
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			outcome := completeGroupedPages(t, pageURLs, testCase.failures)
			if got := len(outcome.settlements); got != 1 {
				t.Fatalf("run settlements = %d, want 1", got)
			}
			if outcome.settlements[0] != testCase.wantSucceeded {
				t.Fatalf(
					"run succeeded = %t, want %t",
					outcome.settlements[0],
					testCase.wantSucceeded,
				)
			}
			wantShutdowns := int32(0)
			if len(testCase.wantFailure) > 0 {
				wantShutdowns = 1
			}
			if outcome.shutdowns != wantShutdowns {
				t.Fatalf("checkpoint shutdowns = %d, want %d", outcome.shutdowns, wantShutdowns)
			}
			assertGroupedCheckpointFailure(t, outcome.checkpointFailure, testCase.wantFailure)
		})
	}
}

type groupedCompletionOutcome struct {
	settlements       []bool
	shutdowns         int32
	checkpointFailure error
}

func completeGroupedPages(
	t *testing.T,
	pageURLs []string,
	failures map[string]error,
) groupedCompletionOutcome {
	t.Helper()
	profile := internalProfile(t)
	identity := []byte("grouped-identity")
	checkpoint := &groupedCompletionCheckpoint{
		scriptedCheckpoint: scriptedCheckpoint{
			snapshot: checkpointSnapshot(
				identity,
				yagocrawlcontract.CrawlOrderPriorityNormal,
			),
		},
		failures: failures,
		expected: int32(len(pageURLs)),
		together: make(chan struct{}),
	}
	var shutdowns atomic.Int32
	frontier := NewFrontier(
		len(pageURLs),
		nil,
		WithCheckpoint(checkpoint),
		WithCheckpointFailureShutdown(func() { shutdowns.Add(1) }),
	)
	settled := make(chan bool, len(pageURLs))
	frontier.SeedRunWithPriority(
		t.Context(),
		CrawlRunSeed{
			Requests:      internalRequests(profile, pageURLs...),
			Provenance:    []byte("grouped-provenance"),
			OrderIdentity: identity,
		},
		profile,
		func(succeeded bool) { settled <- succeeded },
	)
	var completions sync.WaitGroup
	for range pageURLs {
		job := internalReceive(t, frontier)
		completions.Add(1)
		go func() {
			defer completions.Done()
			frontier.Done(job, successfulPageOutcome())
		}()
	}
	completions.Wait()
	frontier.WaitForSettlements()
	close(settled)
	outcome := groupedCompletionOutcome{
		shutdowns:         shutdowns.Load(),
		checkpointFailure: frontier.CheckpointFailure(),
	}
	for succeeded := range settled {
		outcome.settlements = append(outcome.settlements, succeeded)
	}

	return outcome
}

func assertGroupedCheckpointFailure(t *testing.T, got error, want []error) {
	t.Helper()
	if len(want) == 0 {
		if got != nil {
			t.Fatalf("checkpoint failure = %v, want none", got)
		}

		return
	}
	for _, candidate := range want {
		if errors.Is(got, candidate) {
			return
		}
	}
	t.Fatalf("checkpoint failure = %v, want one of %v", got, want)
}

func TestPageCompletionWaitsForItsGroupBeforeSettling(t *testing.T) {
	profile := internalProfile(t)
	identity := []byte("grouped-wait-identity")
	checkpoint := &groupedCompletionCheckpoint{
		scriptedCheckpoint: scriptedCheckpoint{snapshot: checkpointSnapshot(
			identity,
			yagocrawlcontract.CrawlOrderPriorityNormal,
		)},
		expected: 2,
		together: make(chan struct{}),
	}
	frontier := NewFrontier(2, nil, WithCheckpoint(checkpoint))
	settled := make(chan bool, 1)
	seeded := frontier.SeedRunWithPriority(
		t.Context(),
		CrawlRunSeed{
			Requests: internalRequests(
				profile,
				"https://example.org/first",
				"https://example.org/second",
			),
			Provenance:    []byte("grouped-wait-provenance"),
			OrderIdentity: identity,
		},
		profile,
		func(succeeded bool) { settled <- succeeded },
	)
	first := internalReceive(t, frontier)
	second := internalReceive(t, frontier)
	firstDone := make(chan struct{})
	go func() {
		frontier.Done(first, successfulPageOutcome())
		close(firstDone)
	}()
	select {
	case <-firstDone:
		t.Fatal("completion returned before its durable write finished")
	case <-time.After(30 * time.Millisecond):
	}
	if pending := frontier.RunPending(seeded.RunID); pending != 2 {
		t.Fatalf("pending before durable write = %d, want 2", pending)
	}
	frontier.Done(second, successfulPageOutcome())
	<-firstDone
	frontier.WaitForSettlements()
	if succeeded := <-settled; !succeeded {
		t.Fatal("grouped completions settled the run as failed")
	}
	if pending := frontier.RunPending(seeded.RunID); pending != 0 {
		t.Fatalf("pending after durable writes = %d, want 0", pending)
	}
}

func TestPageCompletionsOfOneRunHaveBothWritesInFlight(t *testing.T) {
	profile := internalProfile(t)
	identity := []byte("grouped-overlap-identity")
	checkpoint := &groupedCompletionCheckpoint{
		scriptedCheckpoint: scriptedCheckpoint{snapshot: checkpointSnapshot(
			identity,
			yagocrawlcontract.CrawlOrderPriorityNormal,
		)},
		expected: 2,
		together: make(chan struct{}),
	}
	frontier := NewFrontier(2, nil, WithCheckpoint(checkpoint))
	settled := make(chan bool, 1)
	frontier.SeedRunWithPriority(
		t.Context(),
		CrawlRunSeed{
			Requests: internalRequests(
				profile,
				"https://example.org/first",
				"https://example.org/second",
			),
			Provenance:    []byte("grouped-overlap-provenance"),
			OrderIdentity: identity,
		},
		profile,
		func(succeeded bool) { settled <- succeeded },
	)
	var completions sync.WaitGroup
	for range 2 {
		job := internalReceive(t, frontier)
		completions.Add(1)
		go func() {
			defer completions.Done()
			frontier.Done(job, successfulPageOutcome())
		}()
	}
	completions.Wait()
	frontier.WaitForSettlements()
	if err := frontier.CheckpointFailure(); err != nil {
		t.Fatalf("overlapping completions failed the run: %v", err)
	}
	if succeeded := <-settled; !succeeded {
		t.Fatal("overlapping completions settled the run as failed")
	}
}

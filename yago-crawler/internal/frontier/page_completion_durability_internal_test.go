package frontier

import (
	"testing"

	"github.com/google/uuid"
)

func TestBoundedRecoveryRefillWaitsForInFlightCompletion(t *testing.T) {
	frontier := NewFrontier(8, nil, WithCheckpoint(&scriptedCheckpoint{}))
	profile := internalProfile(t)
	runID := uuid.New()
	frontier.mu.Lock()
	frontier.state.beginRun(runID, []byte("recovery-inflight"), profile, func(bool) {})
	run := frontier.state.runs[runID]
	run.seeding = false
	run.boundedRecovery = true
	run.recoveryUpper = 10
	frontier.mu.Unlock()

	if _, durable := frontier.acquirePageCompletionDurability(runID); !durable {
		t.Fatal("completion durability was not acquired for a persistent run")
	}
	if _, found := frontier.selectBoundedRecoveryRun(); found {
		t.Fatal("bounded recovery refill admitted a run with an in-flight completion")
	}

	frontier.mu.Lock()
	frontier.finishPageCompletionDurabilityLocked(runID, run, nil)
	frontier.mu.Unlock()
	selected, found := frontier.selectBoundedRecoveryRun()
	if !found || selected != runID {
		t.Fatalf("recovery refill after completion = %+v, %t", selected, found)
	}
}

func TestBoundedSeedRefillWaitsForInFlightCompletion(t *testing.T) {
	frontier := NewFrontier(8, nil, WithCheckpoint(&scriptedCheckpoint{}))
	profile := internalProfile(t)
	runID := uuid.New()
	frontier.mu.Lock()
	frontier.state.beginRun(runID, []byte("seed-inflight"), profile, func(bool) {})
	run := frontier.state.runs[runID]
	run.seeding = false
	run.seedRecovery = true
	run.recoveryComplete = true
	run.seedFinishing = true
	frontier.mu.Unlock()

	if _, durable := frontier.acquirePageCompletionDurability(runID); !durable {
		t.Fatal("completion durability was not acquired for a persistent run")
	}
	if _, found := frontier.selectBoundedSeedRefill(); found {
		t.Fatal("bounded seed refill admitted a run with an in-flight completion")
	}

	frontier.mu.Lock()
	frontier.finishPageCompletionDurabilityLocked(runID, run, nil)
	frontier.mu.Unlock()
	selected, found := frontier.selectBoundedSeedRefill()
	if !found || selected.runID != runID {
		t.Fatalf("seed refill after completion = %+v, %t", selected, found)
	}
}

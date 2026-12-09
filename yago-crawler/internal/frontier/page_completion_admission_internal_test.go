package frontier

import (
	"bytes"
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/google/uuid"
)

type completionAdmission struct {
	run     *crawlRun
	durable bool
}

type waitingCompletion struct {
	frontier *Frontier
	runID    uuid.UUID
	run      *crawlRun
	admitted chan completionAdmission
}

func awaitCompletionBlockedOnRunDurability(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		stacks := make([]byte, 1<<16)
		stacks = stacks[:runtime.Stack(stacks, true)]
		if bytes.Contains(stacks, []byte("acquirePageCompletionDurability")) &&
			bytes.Contains(stacks, []byte("RWMutex).RLock")) {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("page completion never waited for run durability")
}

func startWaitingCompletion(t *testing.T) waitingCompletion {
	t.Helper()
	frontier := NewFrontier(8, nil, WithCheckpoint(&scriptedCheckpoint{}))
	runID := uuid.New()
	frontier.mu.Lock()
	frontier.state.beginRun(
		runID,
		[]byte("waiting-completion"),
		internalProfile(t),
		func(bool) {},
	)
	run := frontier.state.runs[runID]
	frontier.mu.Unlock()
	run.durability.Lock()
	waiting := waitingCompletion{
		frontier: frontier,
		runID:    runID,
		run:      run,
		admitted: make(chan completionAdmission, 1),
	}
	go func() {
		current, durable := frontier.acquirePageCompletionDurability(runID)
		waiting.admitted <- completionAdmission{run: current, durable: durable}
	}()
	awaitCompletionBlockedOnRunDurability(t)

	return waiting
}

func (waiting waitingCompletion) finish(t *testing.T) completionAdmission {
	t.Helper()
	waiting.run.durability.Unlock()
	select {
	case result := <-waiting.admitted:
		return result
	case <-time.After(time.Second):
		t.Fatal("waiting completion did not return")
	}

	return completionAdmission{}
}

func (waiting waitingCompletion) requireNothingHeld(t *testing.T) {
	t.Helper()
	if waiting.run.pageCompletionsInFlight != 0 {
		t.Fatalf("in-flight completions = %d, want 0", waiting.run.pageCompletionsInFlight)
	}
	if !waiting.run.durability.TryLock() {
		t.Fatal("refused completion kept the shared durability lock")
	}
	waiting.run.durability.Unlock()
}

func TestPageCompletionDurabilityRefusesRunChangedWhileWaiting(t *testing.T) {
	failure := errors.New("checkpoint failed while completion waited")
	tests := []struct {
		name      string
		change    func(waitingCompletion)
		wantFound bool
	}{
		{
			name:      "checkpoint failure recorded",
			change:    func(waiting waitingCompletion) { waiting.frontier.RecordCheckpointFailure(failure) },
			wantFound: true,
		},
		{
			name: "run removed",
			change: func(waiting waitingCompletion) {
				waiting.frontier.mu.Lock()
				delete(waiting.frontier.state.runs, waiting.runID)
				waiting.frontier.mu.Unlock()
			},
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			waiting := startWaitingCompletion(t)
			testCase.change(waiting)
			result := waiting.finish(t)
			if result.durable {
				t.Fatal("completion was admitted after the run changed")
			}
			if (result.run == waiting.run) != testCase.wantFound {
				t.Fatalf("returned run matches original = %t", result.run == waiting.run)
			}
			waiting.requireNothingHeld(t)
		})
	}
}

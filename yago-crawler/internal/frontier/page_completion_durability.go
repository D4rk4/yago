package frontier

import "github.com/google/uuid"

func (f *Frontier) acquirePageCompletionDurability(runID uuid.UUID) (*crawlRun, bool) {
	f.mu.Lock()
	run := f.state.runs[runID]
	durable := run != nil && f.persistent(run.provenanceValue) && f.checkpointFailure == nil
	f.mu.Unlock()
	if !durable {
		return run, false
	}
	run.durability.RLock()
	f.mu.Lock()
	current := f.state.runs[runID]
	if current != run || f.checkpointFailure != nil {
		f.mu.Unlock()
		run.durability.RUnlock()

		return current, false
	}
	run.pageCompletionsInFlight++
	f.mu.Unlock()

	return run, true
}

func (f *Frontier) finishPageCompletionDurabilityLocked(
	runID uuid.UUID,
	run *crawlRun,
	err error,
) {
	run.pageCompletionsInFlight--
	f.failRunOnCheckpointErrorLocked(runID, run, err)
	run.durability.RUnlock()
}

func (f *Frontier) failRunOnCheckpointErrorLocked(
	runID uuid.UUID,
	run *crawlRun,
	err error,
) {
	if err == nil || f.state.runs[runID] != run {
		return
	}
	f.state.completion.Fail(runID)
	f.recordCheckpointFailureLocked(err)
}

func (run *crawlRun) checkpointReadBlocked() bool {
	return run.awaitingDurability || run.pageCompletionsInFlight > 0
}

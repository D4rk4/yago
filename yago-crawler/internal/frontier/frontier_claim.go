package frontier

import (
	"context"
	"time"

	"github.com/D4rk4/yago/yago-crawler/internal/crawljob"
)

type takeResult uint8

const (
	takeWaiting takeResult = iota
	takeClaimed
	takeStopped
	takeClosed
)

func (f *Frontier) claimNext(
	ctx context.Context,
	now time.Time,
) (crawljob.CrawlJob, time.Duration, takeResult) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if ctx.Err() != nil {
		return crawljob.CrawlJob{}, 0, takeStopped
	}
	if f.checkpointFailure != nil {
		return crawljob.CrawlJob{}, 0, takeClosed
	}
	f.demoteControlBlockedReadyLocked()
	f.refillReadyLocked()
	selection := f.nextDue(now)
	if selection.due {
		return f.claimReadyLocked(selection, now), 0, takeClaimed
	}
	if f.hasPendingReadyCandidateLocked() {
		pendingWait := f.rebuildReadyForDispatchLocked(now)
		rebuilt := f.nextDue(now)
		selection.wait = earlierWait(selection.wait, earlierWait(pendingWait, rebuilt.wait))
		if rebuilt.due {
			return f.claimReadyLocked(rebuilt, now), 0, takeClaimed
		}
	}
	if f.closing && len(f.state.ready) == 0 {
		return crawljob.CrawlJob{}, 0, takeClosed
	}

	return crawljob.CrawlJob{}, selection.wait, takeWaiting
}

func (f *Frontier) claimReadyLocked(selection readySelection, now time.Time) crawljob.CrawlJob {
	job := dispatchedObservation(selection.job, time.Now())
	f.pace.Visited(job, now)
	f.recordRateVisitLocked(selection.job.Provenance, now)
	f.acquireHost(selection.job.URL)
	f.nextDispatchOrder++
	f.dispatchOrder[selection.job.RunID] = f.nextDispatchOrder
	f.recordAutomaticDiscoveryDispatchLocked(selection.job, selection.contended)
	f.removeReadyAtLocked(selection.index)
	f.refillReadyLocked()

	return job
}

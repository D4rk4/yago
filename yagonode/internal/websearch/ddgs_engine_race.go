package websearch

import (
	"context"
	"slices"
	"time"
)

const engineHedgeDelay = 50 * time.Millisecond

type engineRace struct {
	provider *DDGSProvider
	ctx      context.Context
	query    providerQuery
	engines  []engine
	attempts chan engineAttempt
	launched int
	finished int
	errors   []error
}

func newEngineRace(
	provider *DDGSProvider,
	ctx context.Context,
	query providerQuery,
) *engineRace {
	engines := make([]engine, 0, len(provider.engines))
	for _, backend := range provider.engines {
		if enginePermitsSafeSearch(backend, query.safeSearch) &&
			provider.engineReady(backend.name) {
			engines = append(engines, backend)
		}
	}

	return &engineRace{
		provider: provider,
		ctx:      ctx,
		query:    query,
		engines:  engines,
		attempts: make(chan engineAttempt, len(engines)),
		errors:   make([]error, len(engines)),
	}
}

func (r *engineRace) run() ([]Result, error) {
	if len(r.engines) == 0 {
		return nil, errWebSearchEnginesUnavailable
	}
	ctx, cancel := context.WithCancel(r.ctx)
	defer cancel()
	r.ctx = ctx
	pendingLaunches := 1
	hedge := time.NewTimer(engineHedgeDelay)
	defer hedge.Stop()

	for r.finished < len(r.engines) {
		var admission chan struct{}
		if pendingLaunches > 0 {
			admission = r.provider.admission.slots
		}
		select {
		case <-r.ctx.Done():
			return r.completedResults()
		case admission <- struct{}{}:
			if r.launchNext() {
				pendingLaunches--
			}
			pendingLaunches = min(pendingLaunches, len(r.engines)-r.launched)
			resetHedge(hedge, r.launched+pendingLaunches < len(r.engines))
		case attempt := <-r.attempts:
			ready := r.drainReady(attempt)
			if results := r.evaluate(ready); len(results) > 0 {
				return results, nil
			}
			remaining := len(r.engines) - r.launched - pendingLaunches
			pendingLaunches += min(len(ready), remaining)
			resetHedge(hedge, r.launched+pendingLaunches < len(r.engines))
		case <-hedge.C:
			if r.launched+pendingLaunches < len(r.engines) {
				pendingLaunches++
			}
			resetHedge(hedge, r.launched+pendingLaunches < len(r.engines))
		}
	}

	return nil, r.exhaustedOutcome()
}

func (r *engineRace) launchNext() bool {
	preference := r.launched
	backend := r.engines[preference]
	r.launched++
	generation, admitted := r.provider.admitEngine(backend.name)
	if !admitted {
		r.provider.admission.release()
		r.finished++
		r.errors[preference] = errWebSearchEnginesUnavailable

		return false
	}
	go func() {
		attempt := r.provider.fetch(r.ctx, backend, r.query)
		attempt.preference = preference
		r.provider.finishEngine(r.ctx, generation, attempt)
		r.provider.admission.release()
		r.attempts <- attempt
	}()

	return true
}

func (r *engineRace) drainReady(first engineAttempt) []engineAttempt {
	ready := []engineAttempt{first}
	for {
		select {
		case attempt := <-r.attempts:
			ready = append(ready, attempt)
		default:
			slices.SortFunc(ready, func(left, right engineAttempt) int {
				return left.preference - right.preference
			})

			return ready
		}
	}
}

func (r *engineRace) evaluate(attempts []engineAttempt) []Result {
	for _, attempt := range attempts {
		r.finished++
		fetched := len(attempt.results)
		if attempt.err == nil {
			switch {
			case r.query.acceptResults != nil:
				attempt.results = r.query.acceptResults(attempt.results)
			case r.provider.accept != nil:
				attempt.results = r.provider.accept(r.query.submittedText, attempt.results)
			}
			if len(attempt.results) > 0 {
				attempt.results = novelContribution(
					capResults(attempt.results, r.provider.cachedResultLimit()),
					r.query.known(r.ctx),
				)
			}
		}
		attempt.log(r.ctx, fetched)
		r.errors[attempt.preference] = attempt.err
		if attempt.err == nil && len(attempt.results) > 0 {
			return attempt.results
		}
	}

	return nil
}

func resetHedge(timer *time.Timer, pending bool) {
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	if pending {
		timer.Reset(engineHedgeDelay)
	}
}

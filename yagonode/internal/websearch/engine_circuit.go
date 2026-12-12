package websearch

import (
	"context"
	"errors"
	"time"
)

type engineCircuit struct {
	generation uint64
	pause      time.Duration
	until      time.Time
	recovering bool
}

func (c engineCircuit) ready(now time.Time) bool {
	return !c.recovering && !now.Before(c.until)
}

func (p *DDGSProvider) engineReady(name string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.circuits[name].ready(p.now())
}

func (p *DDGSProvider) admitEngine(name string) (uint64, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	circuit := p.circuits[name]
	if !circuit.ready(p.now()) {
		return 0, false
	}
	if circuit.pause > 0 {
		circuit.recovering = true
		p.circuits[name] = circuit
	}

	return circuit.generation, true
}

func (p *DDGSProvider) finishEngine(ctx context.Context, generation uint64, attempt engineAttempt) {
	p.mu.Lock()
	defer p.mu.Unlock()
	name := attempt.backend.name
	circuit := p.circuits[name]
	if circuit.generation != generation {
		return
	}
	circuit.recovering = false
	switch {
	case ctx.Err() != nil || errors.Is(attempt.err, context.Canceled):
	case attempt.err != nil:
		circuit.generation++
		circuit.pause = min(maxBackoff, max(minBackoff, 2*circuit.pause))
		circuit.until = p.now().Add(max(circuit.pause, attempt.retryAfter))
	default:
		circuit = engineCircuit{generation: generation}
	}
	p.circuits[name] = circuit
}

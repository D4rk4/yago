package shardvault

import (
	"context"
	"fmt"
	"sync"
)

type writeAdmission struct {
	lock             sync.Mutex
	changed          chan struct{}
	concurrent       int
	contended        bool
	pendingContended int
	nextTurn         *concurrentTurn
}

func (a *writeAdmission) enterConcurrent(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("acquire concurrent write: %w", err)
	}
	if turn := a.claimConcurrentPlace(); turn != nil {
		select {
		case <-ctx.Done():
			a.abandonTurn(turn)

			return fmt.Errorf("acquire concurrent write: %w", ctx.Err())
		case <-turn.opened:
		}
	}
	if err := ctx.Err(); err != nil {
		a.leaveConcurrent()

		return fmt.Errorf("acquire concurrent write: %w", err)
	}

	return nil
}

func (a *writeAdmission) leaveConcurrent() {
	a.lock.Lock()
	a.concurrent--
	if a.concurrent == 0 && a.pendingContended > 0 {
		a.notifyLocked()
	}
	a.lock.Unlock()
}

func (a *writeAdmission) enterContended(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("acquire contended write: %w", err)
	}
	a.lock.Lock()
	a.pendingContended++
	a.lock.Unlock()
	for {
		if err := ctx.Err(); err != nil {
			a.cancelContendedWait()

			return fmt.Errorf("acquire contended write: %w", err)
		}
		a.lock.Lock()
		if !a.contended && a.concurrent == 0 {
			a.pendingContended--
			a.contended = true
			a.lock.Unlock()
			if err := ctx.Err(); err != nil {
				a.leaveContended()

				return fmt.Errorf("acquire contended write: %w", err)
			}

			return nil
		}
		changed := a.changedLocked()
		a.lock.Unlock()
		select {
		case <-ctx.Done():
			a.cancelContendedWait()

			return fmt.Errorf("acquire contended write: %w", ctx.Err())
		case <-changed:
		}
	}
}

func (a *writeAdmission) leaveContended() {
	a.lock.Lock()
	a.contended = false
	a.openTurnLocked()
	a.notifyLocked()
	a.lock.Unlock()
}

func (a *writeAdmission) cancelContendedWait() {
	a.lock.Lock()
	a.pendingContended--
	if a.pendingContended == 0 && !a.contended {
		a.openTurnLocked()
	}
	a.lock.Unlock()
}

func (a *writeAdmission) changedLocked() chan struct{} {
	if a.changed == nil {
		a.changed = make(chan struct{})
	}

	return a.changed
}

func (a *writeAdmission) notifyLocked() {
	if a.changed == nil {
		return
	}
	close(a.changed)
	a.changed = nil
}

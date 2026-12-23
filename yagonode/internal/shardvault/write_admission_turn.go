package shardvault

type concurrentTurn struct {
	opened  chan struct{}
	waiting int
}

func (a *writeAdmission) claimConcurrentPlace() *concurrentTurn {
	a.lock.Lock()
	defer a.lock.Unlock()
	if !a.contended && a.pendingContended == 0 {
		a.concurrent++

		return nil
	}
	if a.nextTurn == nil {
		a.nextTurn = &concurrentTurn{opened: make(chan struct{})}
	}
	a.nextTurn.waiting++

	return a.nextTurn
}

func (a *writeAdmission) openTurnLocked() {
	if a.nextTurn == nil {
		return
	}
	a.concurrent += a.nextTurn.waiting
	close(a.nextTurn.opened)
	a.nextTurn = nil
}

func (a *writeAdmission) abandonTurn(turn *concurrentTurn) {
	a.lock.Lock()
	unopened := a.nextTurn == turn
	if unopened {
		turn.waiting--
	}
	a.lock.Unlock()
	if !unopened {
		a.leaveConcurrent()
	}
}

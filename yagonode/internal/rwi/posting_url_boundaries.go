package rwi

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/D4rk4/yago/yagomodel"
)

type PostingURLBoundaries struct {
	mutex   sync.Mutex
	entries map[yagomodel.Hash]*postingURLBoundary
}

type postingURLBoundary struct {
	readers    int
	writer     bool
	waiters    []*postingURLWaiter
	references int
}

type postingURLWaiter struct {
	write bool
	ready chan struct{}
}

type postingURLReservation struct {
	owner    yagomodel.Hash
	boundary *postingURLBoundary
}

type PostingReservation struct {
	once       sync.Once
	boundaries *PostingURLBoundaries
	entries    []postingURLReservation
	write      bool
}

func (b *PostingURLBoundaries) ReserveAppend(
	ctx context.Context,
	owners []yagomodel.Hash,
) (*PostingReservation, error) {
	return b.reserve(ctx, owners, false)
}

func (b *PostingURLBoundaries) ReserveMutation(
	ctx context.Context,
	owners []yagomodel.Hash,
) (*PostingReservation, error) {
	return b.reserve(ctx, owners, true)
}

func (b *PostingURLBoundaries) reserve(
	ctx context.Context,
	owners []yagomodel.Hash,
	write bool,
) (*PostingReservation, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("reserve posting URLs: %w", err)
	}
	ordered := slices.Clone(owners)
	slices.Sort(ordered)
	ordered = slices.Compact(ordered)
	reservation := &PostingReservation{boundaries: b, write: write}
	for _, owner := range ordered {
		boundary, err := b.enter(ctx, owner, write)
		if err != nil {
			reservation.Release()
			return nil, fmt.Errorf("reserve posting URLs: %w", err)
		}
		reservation.entries = append(reservation.entries, postingURLReservation{owner, boundary})
	}
	if err := ctx.Err(); err != nil {
		reservation.Release()
		return nil, fmt.Errorf("reserve posting URLs: %w", err)
	}
	return reservation, nil
}

func (r *PostingReservation) Release() {
	r.once.Do(func() {
		for _, entry := range slices.Backward(r.entries) {
			r.boundaries.leave(entry.owner, entry.boundary, r.write)
		}
	})
}

func (b *PostingURLBoundaries) enter(
	ctx context.Context,
	owner yagomodel.Hash,
	write bool,
) (*postingURLBoundary, error) {
	b.mutex.Lock()
	if err := ctx.Err(); err != nil {
		b.mutex.Unlock()
		return nil, fmt.Errorf("wait for posting URL: %w", err)
	}
	if b.entries == nil {
		b.entries = make(map[yagomodel.Hash]*postingURLBoundary)
	}
	boundary := b.entries[owner]
	if boundary == nil {
		boundary = &postingURLBoundary{}
		b.entries[owner] = boundary
	}
	boundary.references++
	if len(boundary.waiters) == 0 && !boundary.writer && (!write || boundary.readers == 0) {
		boundary.grant(write)
		b.mutex.Unlock()
		return boundary, nil
	}
	waiter := &postingURLWaiter{write: write, ready: make(chan struct{})}
	boundary.waiters = append(boundary.waiters, waiter)
	b.mutex.Unlock()
	if err := b.wait(ctx, owner, boundary, waiter); err != nil {
		return nil, err
	}
	return boundary, nil
}

func (b *PostingURLBoundaries) wait(
	ctx context.Context,
	owner yagomodel.Hash,
	boundary *postingURLBoundary,
	waiter *postingURLWaiter,
) error {
	select {
	case <-waiter.ready:
		if err := ctx.Err(); err == nil {
			return nil
		}
	case <-ctx.Done():
	}
	b.cancelWait(owner, boundary, waiter)
	return fmt.Errorf("wait for posting URL: %w", ctx.Err())
}

func (b *PostingURLBoundaries) cancelWait(
	owner yagomodel.Hash,
	boundary *postingURLBoundary,
	waiter *postingURLWaiter,
) {
	b.mutex.Lock()
	index := slices.Index(boundary.waiters, waiter)
	if index >= 0 {
		boundary.waiters = slices.Delete(boundary.waiters, index, index+1)
		boundary.references--
		boundary.grantWaiters()
	} else {
		b.leaveLocked(owner, boundary, waiter.write)
	}
	b.mutex.Unlock()
}

func (b *PostingURLBoundaries) leave(
	owner yagomodel.Hash,
	boundary *postingURLBoundary,
	write bool,
) {
	b.mutex.Lock()
	b.leaveLocked(owner, boundary, write)
	b.mutex.Unlock()
}

func (b *PostingURLBoundaries) leaveLocked(
	owner yagomodel.Hash,
	boundary *postingURLBoundary,
	write bool,
) {
	boundary.release(write)
	boundary.references--
	boundary.grantWaiters()
	if boundary.references == 0 {
		delete(b.entries, owner)
	}
}

func (b *postingURLBoundary) grant(write bool) {
	if write {
		b.writer = true
	} else {
		b.readers++
	}
}

func (b *postingURLBoundary) release(write bool) {
	if write {
		b.writer = false
	} else {
		b.readers--
	}
}

func (b *postingURLBoundary) grantWaiters() {
	if b.writer {
		return
	}
	for len(b.waiters) > 0 {
		waiter := b.waiters[0]
		if waiter.write && b.readers > 0 {
			return
		}
		clear(b.waiters[:1])
		b.waiters = b.waiters[1:]
		b.grant(waiter.write)
		close(waiter.ready)
		if waiter.write {
			return
		}
	}
}

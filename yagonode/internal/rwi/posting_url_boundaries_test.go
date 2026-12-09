package rwi

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagomodel"
)

type postingReservationResult struct {
	reservation *PostingReservation
	err         error
}

func startPostingReservation(
	ctx context.Context,
	boundaries *PostingURLBoundaries,
	owners []yagomodel.Hash,
	mutation bool,
) <-chan postingReservationResult {
	result := make(chan postingReservationResult, 1)
	go func() {
		var reservation *PostingReservation
		var err error
		if mutation {
			reservation, err = boundaries.ReserveMutation(ctx, owners)
		} else {
			reservation, err = boundaries.ReserveAppend(ctx, owners)
		}
		result <- postingReservationResult{reservation: reservation, err: err}
	}()
	return result
}

func awaitPostingReservation(
	t *testing.T,
	result <-chan postingReservationResult,
) *PostingReservation {
	t.Helper()
	select {
	case outcome := <-result:
		if outcome.err != nil || outcome.reservation == nil {
			t.Fatalf("reservation = %v, error = %v", outcome.reservation, outcome.err)
		}
		return outcome.reservation
	case <-time.After(3 * time.Second):
		t.Fatal("reservation did not complete")
		return nil
	}
}

func awaitPostingCancellation(t *testing.T, result <-chan postingReservationResult) {
	t.Helper()
	select {
	case outcome := <-result:
		if !errors.Is(outcome.err, context.Canceled) || outcome.reservation != nil {
			t.Fatalf("canceled reservation = %v, error = %v", outcome.reservation, outcome.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("reservation ignored cancellation")
	}
}

func waitPostingURLQueue(
	t *testing.T,
	boundaries *PostingURLBoundaries,
	owner yagomodel.Hash,
	want int,
) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		boundaries.mutex.Lock()
		boundary := boundaries.entries[owner]
		queued := 0
		if boundary != nil {
			queued = len(boundary.waiters)
		}
		boundaries.mutex.Unlock()
		if queued == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("owner queue = %d, want %d", queued, want)
		}
		runtime.Gosched()
	}
}

func assertPostingURLRegistrySize(t *testing.T, boundaries *PostingURLBoundaries, want int) {
	t.Helper()
	boundaries.mutex.Lock()
	got := len(boundaries.entries)
	boundaries.mutex.Unlock()
	if got != want {
		t.Fatalf("retained URL boundaries = %d, want %d", got, want)
	}
}

func TestPostingURLOwnerKeysAreExact(t *testing.T) {
	boundaries := &PostingURLBoundaries{}
	held, err := boundaries.ReserveMutation(t.Context(), []yagomodel.Hash{""})
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	ctx, cancel := context.WithCancel(t.Context())
	blocked := startPostingReservation(ctx, boundaries, []yagomodel.Hash{""}, false)
	waitPostingURLQueue(t, boundaries, "", 1)
	cancel()
	awaitPostingCancellation(t, blocked)
	other, err := boundaries.ReserveMutation(t.Context(), []yagomodel.Hash{"aaaaaaaaaaaa"})
	if err != nil {
		t.Fatal(err)
	}
	other.Release()
	held.Release()
	assertPostingURLRegistrySize(t, boundaries, 0)
}

func TestPostingURLSharedReservationsExcludeMutation(t *testing.T) {
	boundaries := &PostingURLBoundaries{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	owner := yagomodel.Hash("aaaaaaaaaaaa")
	first, err := boundaries.ReserveAppend(ctx, []yagomodel.Hash{owner})
	if err != nil {
		t.Fatal(err)
	}
	defer first.Release()
	second, err := boundaries.ReserveAppend(ctx, []yagomodel.Hash{owner})
	if err != nil {
		t.Fatal(err)
	}
	defer second.Release()
	mutation := startPostingReservation(ctx, boundaries, []yagomodel.Hash{owner}, true)
	waitPostingURLQueue(t, boundaries, owner, 1)
	first.Release()
	waitPostingURLQueue(t, boundaries, owner, 1)
	select {
	case <-mutation:
		t.Fatal("mutation crossed a shared reservation")
	default:
	}
	second.Release()
	exclusive := awaitPostingReservation(t, mutation)
	defer exclusive.Release()
	blockedRead := startPostingReservation(ctx, boundaries, []yagomodel.Hash{owner}, false)
	waitPostingURLQueue(t, boundaries, owner, 1)
	blockedWrite := startPostingReservation(ctx, boundaries, []yagomodel.Hash{owner}, true)
	waitPostingURLQueue(t, boundaries, owner, 2)
	exclusive.Release()
	read := awaitPostingReservation(t, blockedRead)
	waitPostingURLQueue(t, boundaries, owner, 1)
	read.Release()
	last := awaitPostingReservation(t, blockedWrite)
	last.Release()
	assertPostingURLRegistrySize(t, boundaries, 0)
}

func TestPostingURLQueuedMutationPreventsNewReaders(t *testing.T) {
	boundaries := &PostingURLBoundaries{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	owner := yagomodel.Hash("aaaaaaaaaaaa")
	other := yagomodel.Hash("bbbbbbbbbbbb")
	first, err := boundaries.ReserveAppend(ctx, []yagomodel.Hash{owner})
	if err != nil {
		t.Fatal(err)
	}
	defer first.Release()
	mutation := startPostingReservation(ctx, boundaries, []yagomodel.Hash{owner}, true)
	waitPostingURLQueue(t, boundaries, owner, 1)
	lateRead := startPostingReservation(ctx, boundaries, []yagomodel.Hash{owner}, false)
	waitPostingURLQueue(t, boundaries, owner, 2)
	unrelated, err := boundaries.ReserveMutation(ctx, []yagomodel.Hash{other})
	if err != nil {
		t.Fatal(err)
	}
	unrelated.Release()
	first.Release()
	exclusive := awaitPostingReservation(t, mutation)
	defer exclusive.Release()
	waitPostingURLQueue(t, boundaries, owner, 1)
	select {
	case <-lateRead:
		t.Fatal("new reader crossed the queued mutation")
	default:
	}
	exclusive.Release()
	read := awaitPostingReservation(t, lateRead)
	read.Release()
	assertPostingURLRegistrySize(t, boundaries, 0)
}

func TestPostingURLCanceledMutationReleasesQueuedReader(t *testing.T) {
	boundaries := &PostingURLBoundaries{}
	owner := yagomodel.Hash("aaaaaaaaaaaa")
	first, err := boundaries.ReserveAppend(t.Context(), []yagomodel.Hash{owner})
	if err != nil {
		t.Fatal(err)
	}
	defer first.Release()
	ctx, cancel := context.WithCancel(t.Context())
	mutation := startPostingReservation(ctx, boundaries, []yagomodel.Hash{owner}, true)
	waitPostingURLQueue(t, boundaries, owner, 1)
	read := startPostingReservation(t.Context(), boundaries, []yagomodel.Hash{owner}, false)
	waitPostingURLQueue(t, boundaries, owner, 2)
	cancel()
	awaitPostingCancellation(t, mutation)
	second := awaitPostingReservation(t, read)
	second.Release()
	first.Release()
	assertPostingURLRegistrySize(t, boundaries, 0)
}

func TestPostingURLCancellationReleasesPartialAcquisition(t *testing.T) {
	for _, mutation := range []bool{false, true} {
		t.Run(fmt.Sprintf("mutation=%t", mutation), func(t *testing.T) {
			boundaries := &PostingURLBoundaries{}
			first := yagomodel.Hash("aaaaaaaaaaaa")
			last := yagomodel.Hash("bbbbbbbbbbbb")
			held, err := boundaries.ReserveMutation(t.Context(), []yagomodel.Hash{last})
			if err != nil {
				t.Fatal(err)
			}
			defer held.Release()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			result := startPostingReservation(
				ctx,
				boundaries,
				[]yagomodel.Hash{last, first},
				mutation,
			)
			waitPostingURLQueue(t, boundaries, last, 1)
			blockedCtx, stop := context.WithCancel(t.Context())
			blocked := startPostingReservation(
				blockedCtx,
				boundaries,
				[]yagomodel.Hash{first},
				true,
			)
			waitPostingURLQueue(t, boundaries, first, 1)
			cancel()
			awaitPostingCancellation(t, result)
			other := awaitPostingReservation(t, blocked)
			other.Release()
			stop()
			assertPostingURLRegistrySize(t, boundaries, 1)
			held.Release()
			assertPostingURLRegistrySize(t, boundaries, 0)
		})
	}
}

func TestPostingURLCanceledGrantedWaiterUnblocksNext(t *testing.T) {
	for _, mutation := range []bool{false, true} {
		t.Run(fmt.Sprintf("mutation=%t", mutation), func(t *testing.T) {
			boundaries := &PostingURLBoundaries{}
			owner := yagomodel.Hash("aaaaaaaaaaaa")
			held, err := boundaries.ReserveMutation(t.Context(), []yagomodel.Hash{owner})
			if err != nil {
				t.Fatal(err)
			}
			defer held.Release()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			checking := &postingCancelOnCheck{Context: ctx, cancel: cancel}
			first := startPostingReservation(
				checking,
				boundaries,
				[]yagomodel.Hash{owner},
				mutation,
			)
			waitPostingURLQueue(t, boundaries, owner, 1)
			next := startPostingReservation(t.Context(), boundaries, []yagomodel.Hash{owner}, true)
			waitPostingURLQueue(t, boundaries, owner, 2)
			checking.armed.Store(true)
			held.Release()
			awaitPostingCancellation(t, first)
			reservation := awaitPostingReservation(t, next)
			reservation.Release()
			assertPostingURLRegistrySize(t, boundaries, 0)
		})
	}
}

func TestPostingURLReverseOrderAndDuplicatesDoNotDeadlock(t *testing.T) {
	boundaries := &PostingURLBoundaries{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first := yagomodel.Hash("aaaaaaaaaaaa")
	last := yagomodel.Hash("bbbbbbbbbbbb")
	blocker, err := boundaries.ReserveMutation(ctx, []yagomodel.Hash{first})
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Release()
	forward := startPostingReservation(ctx, boundaries, []yagomodel.Hash{first, last}, true)
	waitPostingURLQueue(t, boundaries, first, 1)
	reverse := startPostingReservation(ctx, boundaries, []yagomodel.Hash{last, first, last}, true)
	waitPostingURLQueue(t, boundaries, first, 2)
	blocker.Release()
	one := awaitPostingReservation(t, forward)
	waitPostingURLQueue(t, boundaries, first, 1)
	one.Release()
	two := awaitPostingReservation(t, reverse)
	assertPostingURLRegistrySize(t, boundaries, 2)
	two.Release()
	assertPostingURLRegistrySize(t, boundaries, 0)
}

func TestPostingURLEmptyOwnersAndIdempotentRelease(t *testing.T) {
	boundaries := &PostingURLBoundaries{}
	for _, mutation := range []bool{false, true} {
		result := startPostingReservation(t.Context(), boundaries, nil, mutation)
		reservation := awaitPostingReservation(t, result)
		reservation.Release()
		reservation.Release()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		awaitPostingCancellation(t, startPostingReservation(ctx, boundaries, nil, mutation))
	}
	owner := yagomodel.Hash("aaaaaaaaaaaa")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	first, err := boundaries.ReserveMutation(ctx, []yagomodel.Hash{owner, owner})
	if err != nil {
		t.Fatal(err)
	}
	first.Release()
	second, err := boundaries.ReserveMutation(t.Context(), []yagomodel.Hash{owner})
	if err != nil {
		t.Fatal(err)
	}
	first.Release()
	blockedCtx, stop := context.WithCancel(t.Context())
	blocked := startPostingReservation(blockedCtx, boundaries, []yagomodel.Hash{owner}, false)
	waitPostingURLQueue(t, boundaries, owner, 1)
	stop()
	awaitPostingCancellation(t, blocked)
	second.Release()
	assertPostingURLRegistrySize(t, boundaries, 0)
}

type postingCancelAtCheck struct {
	context.Context
	cancel context.CancelFunc
	checks int
	at     int
}

func (c *postingCancelAtCheck) Err() error {
	c.checks++
	if c.checks == c.at {
		c.cancel()
	}
	if err := c.Context.Err(); err != nil {
		return fmt.Errorf("test context: %w", err)
	}
	return nil
}

func TestPostingURLCancellationBeforeReturnReleasesAcquiredOwners(t *testing.T) {
	boundaries := &PostingURLBoundaries{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	checking := &postingCancelAtCheck{Context: ctx, cancel: cancel, at: 4}
	reservation, err := boundaries.ReserveMutation(checking, []yagomodel.Hash{
		"aaaaaaaaaaaa",
		"bbbbbbbbbbbb",
	})
	if reservation != nil || !errors.Is(err, context.Canceled) {
		if reservation != nil {
			reservation.Release()
		}
		t.Fatalf("canceled reservation = %v, error = %v", reservation, err)
	}
	assertPostingURLRegistrySize(t, boundaries, 0)
}

func TestPostingURLCancellationBetweenOwnersReleasesAcquiredOwner(t *testing.T) {
	boundaries := &PostingURLBoundaries{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	checking := &postingCancelAtCheck{Context: ctx, cancel: cancel, at: 3}
	reservation, err := boundaries.ReserveAppend(checking, []yagomodel.Hash{
		"aaaaaaaaaaaa",
		"bbbbbbbbbbbb",
	})
	if reservation != nil || !errors.Is(err, context.Canceled) {
		if reservation != nil {
			reservation.Release()
		}
		t.Fatalf("canceled reservation = %v, error = %v", reservation, err)
	}
	assertPostingURLRegistrySize(t, boundaries, 0)
}

type postingCancelOnCheck struct {
	context.Context
	cancel context.CancelFunc
	armed  atomic.Bool
}

func (c *postingCancelOnCheck) Err() error {
	if c.armed.Load() {
		c.cancel()
	}
	if err := c.Context.Err(); err != nil {
		return fmt.Errorf("test context: %w", err)
	}
	return nil
}

func TestPostingURLCancellationAfterGrantReleasesReservation(t *testing.T) {
	boundaries := &PostingURLBoundaries{}
	owner := yagomodel.Hash("aaaaaaaaaaaa")
	held, err := boundaries.ReserveMutation(t.Context(), []yagomodel.Hash{owner})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	checking := &postingCancelOnCheck{Context: ctx, cancel: cancel}
	result := startPostingReservation(checking, boundaries, []yagomodel.Hash{owner}, false)
	waitPostingURLQueue(t, boundaries, owner, 1)
	checking.armed.Store(true)
	held.Release()
	awaitPostingCancellation(t, result)
	assertPostingURLRegistrySize(t, boundaries, 0)
	next, err := boundaries.ReserveMutation(t.Context(), []yagomodel.Hash{owner})
	if err != nil {
		t.Fatal(err)
	}
	next.Release()
	assertPostingURLRegistrySize(t, boundaries, 0)
}

func TestPostingURLRegistryDropsIdleOwners(t *testing.T) {
	boundaries := &PostingURLBoundaries{}
	for number := 0; number < 1000; number++ {
		owner := yagomodel.Hash(fmt.Sprintf("%012d", number))
		reservation, err := boundaries.ReserveAppend(t.Context(), []yagomodel.Hash{owner})
		if err != nil {
			t.Fatal(err)
		}
		assertPostingURLRegistrySize(t, boundaries, 1)
		reservation.Release()
		assertPostingURLRegistrySize(t, boundaries, 0)
	}
}

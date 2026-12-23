package shardvault

import (
	"context"
	"errors"
	"math/rand/v2" // nosemgrep: go.lang.security.audit.crypto.math_random.math-random-used -- seeded PRNG for a reproducible stress test, not security-sensitive
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const admissionTestLimit = 10 * time.Second

type admissionWaitSignal struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (s *admissionWaitSignal) Done() <-chan struct{} {
	s.once.Do(func() { close(s.waiting) })

	return s.Context.Done()
}

type admissionAttempt struct {
	name    string
	signal  *admissionWaitSignal
	outcome chan error
}

func attemptAdmission(
	ctx context.Context,
	name string,
	enter func(context.Context) error,
) admissionAttempt {
	attempt := admissionAttempt{
		name:    name,
		signal:  &admissionWaitSignal{Context: ctx, waiting: make(chan struct{})},
		outcome: make(chan error, 1),
	}
	go func() { attempt.outcome <- enter(attempt.signal) }()

	return attempt
}

func (a admissionAttempt) requireWaiting(t *testing.T) {
	t.Helper()
	select {
	case <-a.signal.waiting:
	case err := <-a.outcome:
		t.Fatalf("%s did not wait, error = %v", a.name, err)
	case <-time.After(admissionTestLimit):
		t.Fatalf("%s did not reach admission", a.name)
	}
}

func (a admissionAttempt) requireEntry(t *testing.T) {
	t.Helper()
	if err := a.result(t); err != nil {
		t.Fatalf("%s did not enter: %v", a.name, err)
	}
}

func (a admissionAttempt) requireEntryBefore(t *testing.T, other admissionAttempt) {
	t.Helper()
	select {
	case err := <-a.outcome:
		if err != nil {
			t.Fatalf("%s did not enter: %v", a.name, err)
		}
	case err := <-other.outcome:
		t.Fatalf("%s entered before %s, error = %v", other.name, a.name, err)
	case <-time.After(admissionTestLimit):
		t.Fatalf("%s did not enter", a.name)
	}
}

func (a admissionAttempt) result(t *testing.T) error {
	t.Helper()
	select {
	case err := <-a.outcome:
		return err
	case <-time.After(admissionTestLimit):
		t.Fatalf("%s did not return", a.name)

		return nil
	}
}

func queueAdmission(
	t *testing.T,
	ctx context.Context,
	name string,
	enter func(context.Context) error,
) admissionAttempt {
	t.Helper()
	attempt := attemptAdmission(ctx, name, enter)
	attempt.requireWaiting(t)

	return attempt
}

func requireConcurrentHolders(t *testing.T, admission *writeAdmission, want int) {
	t.Helper()
	admission.lock.Lock()
	defer admission.lock.Unlock()
	if admission.concurrent != want {
		t.Fatalf("concurrent holders = %d, want %d", admission.concurrent, want)
	}
}

func requireAdmissionUsable(t *testing.T, admission *writeAdmission) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), admissionTestLimit)
	defer cancel()
	if err := admission.enterContended(ctx); err != nil {
		t.Fatalf("next contended writer did not enter: %v", err)
	}
	admission.leaveContended()
	if err := admission.enterConcurrent(ctx); err != nil {
		t.Fatalf("next concurrent writer did not enter: %v", err)
	}
	admission.leaveConcurrent()
}

func TestWaitingWritersAlternateBetweenTheClasses(t *testing.T) {
	admission := &writeAdmission{}
	if err := admission.enterContended(t.Context()); err != nil {
		t.Fatal(err)
	}
	next := queueAdmission(t, t.Context(), "next contended writer", admission.enterContended)
	first := queueAdmission(t, t.Context(), "first concurrent writer", admission.enterConcurrent)
	second := queueAdmission(t, t.Context(), "second concurrent writer", admission.enterConcurrent)

	admission.leaveContended()

	first.requireEntryBefore(t, next)
	second.requireEntryBefore(t, next)
	requireConcurrentHolders(t, admission, 2)
	late := queueAdmission(t, t.Context(), "late concurrent writer", admission.enterConcurrent)
	admission.leaveConcurrent()
	requireConcurrentHolders(t, admission, 1)
	admission.leaveConcurrent()

	next.requireEntryBefore(t, late)
	requireConcurrentHolders(t, admission, 0)
	admission.leaveContended()
	late.requireEntry(t)
	admission.leaveConcurrent()
}

func TestConcurrentWriterIsNotStarvedByAStreamOfContendedWriters(t *testing.T) {
	admission := &writeAdmission{}
	ctx, cancel := context.WithTimeout(t.Context(), admissionTestLimit)
	defer cancel()
	var holds atomic.Int64
	stop := make(chan struct{})
	var writers sync.WaitGroup
	for range 2 {
		writers.Add(1)
		go func() {
			defer writers.Done()
			streamContendedWrites(ctx, admission, &holds, stop)
		}()
	}
	defer func() {
		close(stop)
		writers.Wait()
	}()
	waitForContendedWriter(t, admission)

	for range 50 {
		concurrent := attemptAdmission(ctx, "concurrent writer", admission.enterConcurrent)
		select {
		case <-concurrent.signal.waiting:
		case <-time.After(admissionTestLimit):
			t.Fatal("concurrent writer did not wait behind the contended stream")
		}
		holdsAtWait := holds.Load()
		concurrent.requireEntry(t)
		if passed := holds.Load() - holdsAtWait; passed > 1 {
			t.Fatalf("contended holds before the concurrent writer = %d, want at most 1", passed)
		}
		admission.leaveConcurrent()
	}
}

func streamContendedWrites(
	ctx context.Context,
	admission *writeAdmission,
	holds *atomic.Int64,
	stop <-chan struct{},
) {
	for !closedSignal(stop) {
		if err := admission.enterContended(ctx); err != nil {
			return
		}
		holds.Add(1)
		for !closedSignal(stop) && !contendedWriterWaits(admission) {
			runtime.Gosched()
		}
		admission.leaveContended()
	}
}

func closedSignal(signal <-chan struct{}) bool {
	select {
	case <-signal:
		return true
	default:
		return false
	}
}

func contendedWriterWaits(admission *writeAdmission) bool {
	admission.lock.Lock()
	defer admission.lock.Unlock()

	return admission.pendingContended > 0
}

type admissionOccupancy struct {
	concurrent        atomic.Int32
	contended         atomic.Int32
	overlaps          atomic.Int32
	concurrentEntries atomic.Int32
	contendedEntries  atomic.Int32
}

func (o *admissionOccupancy) writeConcurrently(ctx context.Context, admission *writeAdmission) {
	if err := admission.enterConcurrent(ctx); err != nil {
		return
	}
	o.concurrentEntries.Add(1)
	o.concurrent.Add(1)
	runtime.Gosched()
	if o.contended.Load() != 0 {
		o.overlaps.Add(1)
	}
	o.concurrent.Add(-1)
	admission.leaveConcurrent()
}

func (o *admissionOccupancy) writeExclusively(ctx context.Context, admission *writeAdmission) {
	if err := admission.enterContended(ctx); err != nil {
		return
	}
	o.contendedEntries.Add(1)
	holders := o.contended.Add(1)
	runtime.Gosched()
	if holders != 1 || o.concurrent.Load() != 0 {
		o.overlaps.Add(1)
	}
	o.contended.Add(-1)
	admission.leaveContended()
}

func TestWriteAdmissionClassesNeverOverlap(t *testing.T) {
	admission := &writeAdmission{}
	occupancy := &admissionOccupancy{}
	var writers sync.WaitGroup
	for writer := range 16 {
		writers.Add(1)
		go func() {
			defer writers.Done()
			choices := rand.New(rand.NewPCG(uint64(writer), 1))
			for range 400 {
				ctx, cancel := context.WithCancel(t.Context())
				if choices.IntN(4) == 0 {
					go cancel()
				}
				if choices.IntN(3) == 0 {
					occupancy.writeExclusively(ctx, admission)
				} else {
					occupancy.writeConcurrently(ctx, admission)
				}
				cancel()
			}
		}()
	}
	finished := make(chan struct{})
	go func() {
		writers.Wait()
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(6 * admissionTestLimit):
		t.Fatal("a writer did not leave admission")
	}

	if overlaps := occupancy.overlaps.Load(); overlaps != 0 {
		t.Fatalf("overlapping holds = %d", overlaps)
	}
	if occupancy.concurrentEntries.Load() == 0 || occupancy.contendedEntries.Load() == 0 {
		t.Fatalf("entries: concurrent = %d, contended = %d",
			occupancy.concurrentEntries.Load(), occupancy.contendedEntries.Load())
	}
	requireAdmissionUsable(t, admission)
}

func TestCanceledConcurrentWaiterGivesItsPlaceBack(t *testing.T) {
	t.Run("before its turn", func(t *testing.T) {
		admission := &writeAdmission{}
		if err := admission.enterContended(t.Context()); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		canceled := queueAdmission(t, ctx, "canceled concurrent writer", admission.enterConcurrent)
		next := queueAdmission(t, t.Context(), "next contended writer", admission.enterContended)

		cancel()
		if err := canceled.result(t); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled writer error = %v", err)
		}
		admission.leaveContended()

		next.requireEntry(t)
		admission.leaveContended()
		requireAdmissionUsable(t, admission)
	})
	t.Run("with a granted place", func(t *testing.T) {
		admission := &writeAdmission{}
		if err := admission.enterContended(t.Context()); err != nil {
			t.Fatal(err)
		}
		turn := admission.claimConcurrentPlace()
		admission.leaveContended()

		admission.abandonTurn(turn)

		requireConcurrentHolders(t, admission, 0)
		requireAdmissionUsable(t, admission)
	})
	t.Run("after its turn opened", func(t *testing.T) {
		admission := &writeAdmission{}
		if err := admission.enterContended(t.Context()); err != nil {
			t.Fatal(err)
		}
		next := queueAdmission(t, t.Context(), "next contended writer", admission.enterContended)
		canceled := &turnCancellationContext{admission: admission}
		canceled.Context, canceled.cancel = context.WithCancel(t.Context())

		if err := admission.enterConcurrent(canceled); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled writer error = %v", err)
		}

		next.requireEntry(t)
		admission.leaveContended()
		requireAdmissionUsable(t, admission)
	})
}

type turnCancellationContext struct {
	context.Context
	cancel    context.CancelFunc
	admission *writeAdmission
	once      sync.Once
}

func (c *turnCancellationContext) Done() <-chan struct{} {
	c.once.Do(func() {
		c.admission.leaveContended()
		c.cancel()
	})

	return c.Context.Done()
}

func TestCanceledContendedWaiterOpensTheTurnOnlyWithoutOtherContendedWriters(t *testing.T) {
	t.Run("no other contended writer", func(t *testing.T) {
		admission := &writeAdmission{}
		if err := admission.enterConcurrent(t.Context()); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		contended := queueAdmission(t, ctx, "contended writer", admission.enterContended)
		waiting := queueAdmission(t, t.Context(), "concurrent writer", admission.enterConcurrent)

		cancel()
		if err := contended.result(t); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled writer error = %v", err)
		}

		waiting.requireEntry(t)
		admission.leaveConcurrent()
		admission.leaveConcurrent()
		requireAdmissionUsable(t, admission)
	})
	t.Run("another contended writer holds", func(t *testing.T) {
		admission := &writeAdmission{}
		if err := admission.enterContended(t.Context()); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		contended := queueAdmission(t, ctx, "contended writer", admission.enterContended)
		waiting := queueAdmission(t, t.Context(), "concurrent writer", admission.enterConcurrent)

		cancel()
		if err := contended.result(t); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled writer error = %v", err)
		}

		requireConcurrentHolders(t, admission, 0)
		admission.leaveContended()
		waiting.requireEntry(t)
		admission.leaveConcurrent()
		requireAdmissionUsable(t, admission)
	})
	t.Run("another contended writer waits", func(t *testing.T) {
		admission := &writeAdmission{}
		if err := admission.enterConcurrent(t.Context()); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		canceled := queueAdmission(t, ctx, "canceled contended writer", admission.enterContended)
		remaining := queueAdmission(t, t.Context(), "contended writer", admission.enterContended)
		waiting := queueAdmission(t, t.Context(), "concurrent writer", admission.enterConcurrent)

		cancel()
		if err := canceled.result(t); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled writer error = %v", err)
		}

		requireConcurrentHolders(t, admission, 1)
		admission.leaveConcurrent()
		remaining.requireEntryBefore(t, waiting)
		admission.leaveContended()
		waiting.requireEntry(t)
		admission.leaveConcurrent()
		requireAdmissionUsable(t, admission)
	})
}

func TestConcurrentUpdateCommitsBeforeTheWaitingContendedWrite(t *testing.T) {
	e := openPendingWritesEngine(t, filepath.Join(t.TempDir(), "vault"))
	keys := keysOnOneShard(e, 2)
	var orderLock sync.Mutex
	var order []string
	recorded := func(name, key string) func(vault.EngineTxn) error {
		return func(txn vault.EngineTxn) error {
			orderLock.Lock()
			order = append(order, name)
			orderLock.Unlock()

			return putRecord(key)(txn)
		}
	}
	holdContendedAdmission(t, e)
	outcomes := startContendedWrites(t, e, []func(vault.EngineTxn) error{
		recorded("contended", keys[0]),
	})
	waitForContendedWriter(t, &e.writeAdmission)
	concurrent := attemptAdmission(
		t.Context(),
		"concurrent update",
		func(ctx context.Context) error {
			return e.Update(ctx, recorded("concurrent", keys[1]))
		},
	)
	concurrent.requireWaiting(t)

	e.writeAdmission.leaveContended()

	concurrent.requireEntry(t)
	if err := receiveOutcome(t, outcomes[0]); err != nil {
		t.Fatalf("contended write: %v", err)
	}
	if want := []string{"concurrent", "contended"}; !slices.Equal(order, want) {
		t.Fatalf("write order = %v, want %v", order, want)
	}
	assertSameRecords(t, recordsFor(keys...), readAllRecords(t, e))
}

func TestContendedAdmissionEndsWithTheGroupOfItsHolder(t *testing.T) {
	e := openPendingWritesEngine(t, filepath.Join(t.TempDir(), "vault"))
	keys := keysOnOneShard(e, 4)
	savedCommit := commitTx
	t.Cleanup(func() { commitTx = savedCommit })
	var commits int
	var late []*contendedWrite
	commitTx = func(tx *bolt.Tx) error {
		commits++
		if commits < len(keys) {
			late = append(late, e.contendedWrites.join(t.Context(), putRecord(keys[commits])))
		}

		return savedCommit(tx)
	}

	if err := e.updateInContendedGroup(t.Context(), putRecord(keys[0])); err != nil {
		t.Fatalf("holder write: %v", err)
	}

	if commits != 1 || len(late) != 1 || !e.contendedWrites.holds(late[0]) {
		t.Fatalf(
			"commits = %d, late writes = %d, want the late write left queued",
			commits,
			len(late),
		)
	}
	requireAdmissionUsable(t, &e.writeAdmission)
}

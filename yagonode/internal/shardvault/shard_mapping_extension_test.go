package shardvault

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
	boltErrors "go.etcd.io/bbolt/errors"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestShardMappingExtensionSizes(t *testing.T) {
	const gib = shardMappingUnit
	for _, test := range []struct {
		current int64
		size    int64
		want    int64
	}{
		{4 * gib, 0, 8 * gib},
		{8 * gib, 0, 8 * gib},
		{8 * gib, 2*gib + 1, 9 * gib},
		{12 * gib, 4 * gib, 16 * gib},
		{8 * gib, 8 * gib, 16 * gib},
		{shardMappingLimit, shardMappingLimit, (int64(0xFFFFFFFFFFFF) / gib) * gib},
		{shardMappingLimit, math.MaxInt64, (int64(0xFFFFFFFFFFFF) / gib) * gib},
	} {
		got := nextShardMapping(test.current, test.size)
		if got != test.want {
			t.Fatalf(
				"next mapping for %d, %d = %d; want %d",
				test.current,
				test.size,
				got,
				test.want,
			)
		}
	}
}

func TestShardMappingExtensionThreshold(t *testing.T) {
	const reserve = 4 * shardMappingUnit
	if shardMappingNeedsExtension(2*shardMappingUnit-1, reserve) {
		t.Fatal("mapping extended below the threshold")
	}
	if !shardMappingNeedsExtension(2*shardMappingUnit, reserve) {
		t.Fatal("mapping did not extend at the threshold")
	}
	if shardMappingNeedsExtension(3*shardMappingUnit, 0) {
		t.Fatal("unlimited mapping requested extension")
	}
}

func TestShardMappingSuccessfulCommitRequestsExtension(t *testing.T) {
	for _, atThreshold := range []bool{false, true} {
		t.Run(fmt.Sprintf("at-threshold-%t", atThreshold), func(t *testing.T) {
			testShardMappingCommitThreshold(t, atThreshold)
		})
	}
}

func testShardMappingCommitThreshold(t *testing.T, atThreshold bool) {
	t.Helper()
	e := openTestEngine(t)
	key := keyForShard(t, e, 0)
	original := e.shards[0]
	read, err := original.Begin(false)
	if err != nil {
		t.Fatal(err)
	}
	highWater := read.Size()
	if err := read.Rollback(); err != nil {
		t.Fatal(err)
	}
	original.MaxSize = int(highWater + shardMappingHeadroom)
	if !atThreshold {
		original.MaxSize += original.Info().PageSize
	}
	if err := e.Update(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket(testBucket).Put(key, []byte("committed"))
	}); err != nil {
		t.Fatal(err)
	}
	e.mappingExtensions.active.Wait()
	if (e.shards[0] != original) != atThreshold {
		t.Fatalf("extension at threshold %t = %t", atThreshold, e.shards[0] != original)
	}
	if err := e.View(t.Context(), func(tx vault.EngineTxn) error {
		if string(tx.Bucket(testBucket).Get(key)) != "committed" {
			return errors.New("committed value is absent")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPublishedMaintenanceRequestsExtension(t *testing.T) {
	for _, maintenance := range []string{"provision", "split"} {
		for _, atThreshold := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/at-threshold-%t", maintenance, atThreshold), func(t *testing.T) {
				testPublishedMaintenanceExtension(t, maintenance, atThreshold)
			})
		}
	}
}

func testPublishedMaintenanceExtension(t *testing.T, maintenance string, atThreshold bool) {
	t.Helper()
	e := openTestEngine(t)
	want := writeRecords(t, e, 80)
	source := e.shards[0]
	read, err := source.Begin(false)
	if err != nil {
		t.Fatal(err)
	}
	highWater := read.Size()
	if err := read.Rollback(); err != nil {
		t.Fatal(err)
	}
	source.MaxSize = int(highWater + shardMappingHeadroom)
	if !atThreshold {
		source.MaxSize += source.Info().PageSize
	}
	if maintenance == "provision" {
		err = e.Provision(vault.Name("maintenance-fixture"))
	} else {
		var grew bool
		grew, err = e.SplitStep(t.Context())
		if !grew && err == nil {
			t.Fatal("split did not grow the vault")
		}
	}
	if err != nil {
		t.Fatalf("%s: %v", maintenance, err)
	}
	e.mappingExtensions.active.Wait()
	if (e.shards[0] != source) != atThreshold {
		t.Fatalf(
			"%s extension at threshold %t = %t",
			maintenance,
			atThreshold,
			e.shards[0] != source,
		)
	}
	if maintenance == "split" {
		assertSameRecords(t, want, readAllRecords(t, e))
	} else if err := e.View(t.Context(), func(tx vault.EngineTxn) error {
		if tx.Bucket(vault.Name("maintenance-fixture")) == nil {
			return errors.New("provisioned bucket is absent")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestShardMappingRefusalKeepsPartialCommitAndRequestsEveryShard(t *testing.T) {
	e := openTestEngine(t)
	keys := make([]vault.Key, 3)
	for index := range keys {
		keys[index] = keyForShard(t, e, index)
	}
	var callbacks atomic.Int32
	savedCommit := commitTx
	commitTx = func(tx *bolt.Tx) error {
		if tx.DB() == e.shards[0] || tx.DB() == e.shards[1] {
			return fmt.Errorf("wrapped refusal: %w", boltErrors.ErrMaxSizeReached)
		}
		return savedCommit(tx)
	}
	err := e.Update(t.Context(), func(tx vault.EngineTxn) error {
		callbacks.Add(1)
		for _, key := range keys {
			if err := tx.Bucket(testBucket).Put(key, []byte("value")); err != nil {
				return fmt.Errorf("put fixture value: %w", err)
			}
		}
		return nil
	})
	commitTx = savedCommit
	if !errors.Is(err, boltErrors.ErrMaxSizeReached) {
		t.Fatalf("update error = %v", err)
	}
	var refused *ShardMappingLimitError
	if !errors.As(err, &refused) || refused.ShardID() != 0 {
		t.Fatalf("refusal details = %v", err)
	}
	if callbacks.Load() != 1 {
		t.Fatalf("callback count = %d", callbacks.Load())
	}
	e.mappingExtensions.active.Wait()
	for index := range 2 {
		if got := int64(e.shards[index].MaxSize); got != 8*shardMappingUnit {
			t.Fatalf("shard %d reserve = %d", index, got)
		}
	}
	if got := int64(e.shards[2].MaxSize); got != 4*shardMappingUnit {
		t.Fatalf("successful shard reserve = %d", got)
	}
	assertPartialMappingCommit(t, e, keys)
}

func assertPartialMappingCommit(t *testing.T, e *engine, keys []vault.Key) {
	t.Helper()
	if err := e.View(t.Context(), func(tx vault.EngineTxn) error {
		for index, key := range keys {
			got := tx.Bucket(testBucket).Get(key)
			if index < 2 && got != nil || index == 2 && string(got) != "value" {
				return fmt.Errorf("shard %d value = %q", index, got)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestShardMappingRefusalDoesNotRetryMixedCommitErrors(t *testing.T) {
	e := openTestEngine(t)
	keys := []vault.Key{keyForShard(t, e, 0), keyForShard(t, e, 1)}
	var callbacks atomic.Int32
	savedCommit := commitTx
	commitTx = func(tx *bolt.Tx) error {
		if tx.DB() == e.shards[0] {
			return &shardMaintenanceWaitError{shard: 0}
		}
		return boltErrors.ErrMaxSizeReached
	}
	err := e.Update(t.Context(), func(tx vault.EngineTxn) error {
		callbacks.Add(1)
		for _, key := range keys {
			if err := tx.Bucket(testBucket).Put(key, []byte("value")); err != nil {
				return fmt.Errorf("put fixture value: %w", err)
			}
		}
		return nil
	})
	commitTx = savedCommit
	var refused *ShardMappingLimitError
	if !errors.As(err, &refused) || refused.ShardID() != 1 || callbacks.Load() != 1 {
		t.Fatalf("refusal = %v, callbacks = %d", err, callbacks.Load())
	}
	e.mappingExtensions.active.Wait()
}

func TestShardMappingExtensionCancelsWhileRecoveryExcludesIt(t *testing.T) {
	e := openTestEngine(t)
	e.lifecycle.Lock()
	ctx, cancel := context.WithCancel(t.Context())
	waiting := make(chan struct{})
	observed := &lifecycleWaitContext{Context: ctx, engine: e, waiting: waiting}
	source := e.shards[0]
	result := make(chan error, 1)
	go func() { result <- e.extendShardMapping(observed, 0) }()
	select {
	case <-waiting:
	case err := <-result:
		cancel()
		e.lifecycle.Unlock()
		t.Fatalf("extension did not wait for recovery: %v", err)
	case <-time.After(time.Second):
		cancel()
		e.lifecycle.Unlock()
		<-result
		t.Fatal("extension did not request lifecycle admission")
	}
	cancel()
	if err := receiveOutcome(t, result); !errors.Is(err, context.Canceled) {
		e.lifecycle.Unlock()
		t.Fatalf("extension cancellation = %v", err)
	}
	e.lifecycle.Unlock()
	if e.shards[0] != source || e.shardFailures[0] != nil || e.mappingExtensions.pending[0] {
		t.Fatal("cancelled extension changed the source")
	}
	if err := e.extendShardMapping(t.Context(), 0); err != nil {
		t.Fatalf("extension after recovery: %v", err)
	}
	if e.shards[0] == source {
		t.Fatal("extension after recovery did not replace the source")
	}
}

func TestShardMappingExtensionWaitsForReader(t *testing.T) {
	e := openTestEngine(t)
	key := keyForShard(t, e, 0)
	entered := make(chan struct{})
	resume := make(chan struct{})
	read := make(chan error, 1)
	go func() {
		read <- e.View(t.Context(), func(tx vault.EngineTxn) error {
			_ = tx.Bucket(testBucket).Get(key)
			close(entered)
			<-resume
			return nil
		})
	}()
	<-entered
	old := e.shards[0]
	e.requestShardMappingExtension(0)
	waitForMappingIntent(t, e, 0)
	if old != e.shards[0] {
		t.Fatal("mapping changed while reader was active")
	}
	close(resume)
	if err := <-read; err != nil {
		t.Fatal(err)
	}
	e.mappingExtensions.active.Wait()
	if e.shards[0] == old || int64(e.shards[0].MaxSize) != 8*shardMappingUnit {
		t.Fatal("mapping did not extend after reader left")
	}
}

func waitForMappingIntent(t *testing.T, e *engine, shard int) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		e.shardLeases.lock.Lock()
		pending := len(e.shardLeases.shards[shard].intents) > 0
		e.shardLeases.lock.Unlock()
		if pending {
			return
		}
		select {
		case <-deadline:
			t.Fatal("extension did not request a shard lease")
		default:
			time.Sleep(time.Millisecond)
		}
	}
}

func TestShardMappingExtensionStatFailurePreservesSource(t *testing.T) {
	e := openTestEngine(t)
	key := keyForShard(t, e, 0)
	if err := e.Update(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket(testBucket).Put(key, []byte("retained"))
	}); err != nil {
		t.Fatal(err)
	}
	path := shardPath(e.dir, 0)
	moved := path + ".held"
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Rename(moved, path) })
	source := e.shards[0]
	if err := e.extendShardMapping(t.Context(), 0); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("extension stat error = %v", err)
	}
	if e.shards[0] != source || e.shardFailures[0] != nil {
		t.Fatal("stat failure replaced or disabled the source")
	}
	if err := os.Rename(moved, path); err != nil {
		t.Fatal(err)
	}
	if err := e.extendShardMapping(t.Context(), 0); err != nil {
		t.Fatalf("extension after restoring path: %v", err)
	}
	if err := e.View(t.Context(), func(tx vault.EngineTxn) error {
		if got := tx.Bucket(testBucket).Get(key); string(got) != "retained" {
			return fmt.Errorf("retained value = %q", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestShardMappingExtensionFailureRestoresSource(t *testing.T) {
	e := openTestEngine(t)
	key := keyForShard(t, e, 0)
	if err := e.Update(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket(testBucket).Put(key, []byte("retained"))
	}); err != nil {
		t.Fatal(err)
	}
	savedOpen := openBolt
	openBolt = func(path string, mode os.FileMode, options *bolt.Options) (*bolt.DB, error) {
		if options.MaxSize == int(8*shardMappingUnit) {
			return nil, fmt.Errorf("mmap: %w", syscall.ENOMEM)
		}
		return savedOpen(path, mode, options)
	}
	err := e.extendShardMapping(t.Context(), 0)
	openBolt = savedOpen
	var reservation *ShardReservationError
	if !errors.As(err, &reservation) || reservation.ShardID() != 0 ||
		reservation.RequestedBytes() != 8*shardMappingUnit {
		t.Fatalf("extension error = %v", err)
	}
	if e.shards[0].MaxSize != int(4*shardMappingUnit) {
		t.Fatalf("restored reserve = %d", e.shards[0].MaxSize)
	}
	if err := e.View(t.Context(), func(tx vault.EngineTxn) error {
		if string(tx.Bucket(testBucket).Get(key)) != "retained" {
			return errors.New("source value is absent")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestShardMappingExtensionReportsOtherOpenFailure(t *testing.T) {
	e := openTestEngine(t)
	path := shardPath(e.dir, 0)
	savedOpen := openBolt
	openBolt = func(path string, mode os.FileMode, options *bolt.Options) (*bolt.DB, error) {
		if options.MaxSize == int(8*shardMappingUnit) {
			return nil, syscall.EINVAL
		}
		return savedOpen(path, mode, options)
	}
	err := e.extendShardMapping(t.Context(), 0)
	openBolt = savedOpen
	var reservation *ShardReservationError
	if !errors.Is(err, syscall.EINVAL) || errors.As(err, &reservation) ||
		!strings.Contains(err.Error(), "shard 0") || !strings.Contains(err.Error(), path) {
		t.Fatalf("extension open error = %v", err)
	}
	if int64(e.shards[0].MaxSize) != 4*shardMappingUnit {
		t.Fatalf("restored reserve = %d", e.shards[0].MaxSize)
	}
}

func TestShardMappingExtensionRestoreFailureIsLatched(t *testing.T) {
	e := openTestEngine(t)
	key := keyForShard(t, e, 0)
	savedOpen := openBolt
	openBolt = func(string, os.FileMode, *bolt.Options) (*bolt.DB, error) {
		return nil, syscall.ENOMEM
	}
	err := e.extendShardMapping(t.Context(), 0)
	openBolt = savedOpen
	if !errors.Is(err, syscall.ENOMEM) {
		t.Fatalf("extension error = %v", err)
	}
	if err := e.View(t.Context(), func(tx vault.EngineTxn) error {
		_ = tx.Bucket(testBucket).Get(key)
		return nil
	}); !errors.Is(err, syscall.ENOMEM) {
		t.Fatalf("latched access error = %v", err)
	}
	other := keyForShard(t, e, 1)
	if err := e.Update(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket(testBucket).Put(other, []byte("available"))
	}); err != nil {
		t.Fatalf("unrelated shard: %v", err)
	}
	if err := e.withShard(
		t.Context(),
		0,
		func(*bolt.DB) error { return nil },
	); !errors.Is(
		err,
		syscall.ENOMEM,
	) {
		t.Fatalf("latched maintenance access error = %v", err)
	}
	if err := e.extendShardMapping(t.Context(), 0); !errors.Is(err, syscall.ENOMEM) {
		t.Fatalf("latched extension error = %v", err)
	}
	if _, _, err := e.compactShard(t.Context(), 0); !errors.Is(err, syscall.ENOMEM) {
		t.Fatalf("latched compaction error = %v", err)
	}
	if _, err := e.splitLocked(t.Context()); !errors.Is(err, syscall.ENOMEM) {
		t.Fatalf("latched split error = %v", err)
	}
}

func TestShardMappingExtensionCloseFailureIsLatched(t *testing.T) {
	e := openTestEngine(t)
	key := keyForShard(t, e, 0)
	other := keyForShard(t, e, 1)
	failure := errors.New("close refused")
	source := e.shards[0]
	savedClose := closeDB
	closeDB = func(database *bolt.DB) error {
		if database == source {
			return failure
		}
		return savedClose(database)
	}
	err := e.extendShardMapping(t.Context(), 0)
	closeDB = savedClose
	if !errors.Is(err, failure) {
		t.Fatalf("extension error = %v", err)
	}
	if err := e.View(t.Context(), func(tx vault.EngineTxn) error {
		_ = tx.Bucket(testBucket).Get(key)
		return nil
	}); !errors.Is(err, failure) {
		t.Fatalf("latched access error = %v", err)
	}
	if err := e.Update(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket(testBucket).Put(other, []byte("available"))
	}); err != nil {
		t.Fatalf("unrelated shard: %v", err)
	}
}

func TestCloseCancelsPendingShardMappingExtension(t *testing.T) {
	e := openTestEngine(t)
	key := keyForShard(t, e, 0)
	entered := make(chan struct{})
	resume := make(chan struct{})
	read := make(chan error, 1)
	go func() {
		read <- e.View(t.Context(), func(tx vault.EngineTxn) error {
			_ = tx.Bucket(testBucket).Get(key)
			close(entered)
			<-resume
			return nil
		})
	}()
	<-entered
	e.requestShardMappingExtension(0)
	waitForMappingIntent(t, e, 0)
	closed := make(chan error, 1)
	go func() { closed <- e.Close() }()
	deadline := time.After(3 * time.Second)
	for {
		e.mappingExtensions.lock.Lock()
		stopped := e.mappingExtensions.stopped
		e.mappingExtensions.lock.Unlock()
		if stopped {
			break
		}
		select {
		case <-deadline:
			close(resume)
			t.Fatal("close did not cancel extension")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	close(resume)
	if err := <-read; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("close did not complete")
	}
}

func TestShardMappingExtensionFailureIsLoggedAndCanRetry(t *testing.T) {
	e := openTestEngine(t)
	key := keyForShard(t, e, 0)
	if err := e.Update(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket(testBucket).Put(key, []byte("retained"))
	}); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	savedOpen := openBolt
	openBolt = func(path string, mode os.FileMode, options *bolt.Options) (*bolt.DB, error) {
		if options.MaxSize == int(8*shardMappingUnit) {
			return nil, syscall.ENOMEM
		}
		return savedOpen(path, mode, options)
	}
	t.Cleanup(func() { openBolt = savedOpen })
	e.requestShardMappingExtension(0)
	e.mappingExtensions.active.Wait()
	openBolt = savedOpen
	if !strings.Contains(output.String(), shardMappingExtensionLog) ||
		!strings.Contains(output.String(), `"level":"ERROR"`) {
		t.Fatalf("extension failure log = %s", output.String())
	}
	if e.mappingExtensions.pending[0] || int64(e.shards[0].MaxSize) != 4*shardMappingUnit {
		t.Fatal("failed extension did not restore the source and clear the request")
	}
	e.requestShardMappingExtension(0)
	e.mappingExtensions.active.Wait()
	if int64(e.shards[0].MaxSize) != 8*shardMappingUnit {
		t.Fatal("extension retry did not publish the larger reserve")
	}
	if err := e.View(t.Context(), func(tx vault.EngineTxn) error {
		if got := tx.Bucket(testBucket).Get(key); string(got) != "retained" {
			return fmt.Errorf("retained value = %q", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCloseRejectsExtensionRequestedByActiveCommit(t *testing.T) {
	e := openTestEngine(t)
	key := keyForShard(t, e, 0)
	e.shards[0].MaxSize = int(shardMappingHeadroom)
	entered := make(chan struct{})
	resume := make(chan struct{})
	savedCommit := commitTx
	commitTx = func(tx *bolt.Tx) error {
		close(entered)
		<-resume
		return savedCommit(tx)
	}
	t.Cleanup(func() { commitTx = savedCommit })
	updated := make(chan error, 1)
	go func() {
		updated <- e.Update(t.Context(), func(tx vault.EngineTxn) error {
			return tx.Bucket(testBucket).Put(key, []byte("committed"))
		})
	}()
	<-entered
	closed := make(chan error, 1)
	go func() { closed <- e.Close() }()
	deadline := time.After(3 * time.Second)
	for {
		e.mappingExtensions.lock.Lock()
		stopped := e.mappingExtensions.stopped
		e.mappingExtensions.lock.Unlock()
		if stopped {
			break
		}
		select {
		case <-deadline:
			close(resume)
			<-updated
			<-closed
			t.Fatal("close did not stop extensions")
		default:
		}
	}
	close(resume)
	if err := receiveOutcome(t, updated); err != nil {
		t.Fatalf("active commit: %v", err)
	}
	if err := receiveOutcome(t, closed); err != nil {
		t.Fatalf("close: %v", err)
	}
	commitTx = savedCommit
	if e.mappingExtensions.pending[0] {
		t.Fatal("close accepted an extension from the active commit")
	}
	reopened, err := openEngine(e.dir, 1<<20)
	if err != nil {
		t.Fatalf("reopen after close: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	if err := reopened.View(t.Context(), func(tx vault.EngineTxn) error {
		if got := tx.Bucket(testBucket).Get(key); string(got) != "committed" {
			return fmt.Errorf("committed value = %q", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestShardMappingExtensionCoalescesAndLimitsCeilingLog(t *testing.T) {
	e := openTestEngine(t)
	if err := e.extendShardMapping(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	var logs atomic.Int32
	previous := slog.Default()
	slog.SetDefault(slog.New(countMappingLogs{count: &logs}))
	defer slog.SetDefault(previous)
	intent := e.shardLeases.intent(0)
	if err := e.shardLeases.acquireExclusive(context.Background(), 0, intent); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		e.requestShardMappingExtension(0)
	}
	e.shardLeases.releaseExclusive(0, intent)
	e.mappingExtensions.active.Wait()
	if logs.Load() != 1 {
		t.Fatalf("ceiling logs = %d", logs.Load())
	}
	if err := e.extendShardMapping(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	if logs.Load() != 1 {
		t.Fatalf("repeated ceiling logs = %d", logs.Load())
	}
	if err := e.extendShardMapping(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if err := e.extendShardMapping(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if logs.Load() != 2 {
		t.Fatalf("per-shard ceiling logs = %d", logs.Load())
	}
}

type countMappingLogs struct{ count *atomic.Int32 }

func (h countMappingLogs) Enabled(context.Context, slog.Level) bool { return true }
func (h countMappingLogs) Handle(_ context.Context, record slog.Record) error {
	if record.Message == shardMappingCeilingLog && record.Level == slog.LevelError {
		h.count.Add(1)
	}
	return nil
}
func (h countMappingLogs) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h countMappingLogs) WithGroup(string) slog.Handler      { return h }

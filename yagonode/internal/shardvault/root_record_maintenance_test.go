package shardvault

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestCleanMaintenanceSkipsRecovery(t *testing.T) {
	for _, operation := range []string{"compact", "split"} {
		t.Run(operation, func(t *testing.T) { testCleanMaintenanceSkipsRecovery(t, operation) })
	}
}

func testCleanMaintenanceSkipsRecovery(t *testing.T, operation string) {
	shardEngine := openTestEngine(t)
	var recoveries atomic.Int32
	recover := recoverCompactionRootRecords
	recoverCompactionRootRecords = func(engine *engine, ctx context.Context, logger *slog.Logger) error {
		recoveries.Add(1)
		return recover(engine, ctx, logger)
	}
	t.Cleanup(func() { recoverCompactionRootRecords = recover })
	shardEngine.lifecycle.RLock()
	result := make(chan error, 1)
	go func() {
		if operation == "compact" {
			_, err := shardEngine.Compact(t.Context())
			result <- err
			return
		}
		_, err := shardEngine.SplitStep(t.Context())
		result <- err
	}()
	select {
	case err := <-result:
		shardEngine.lifecycle.RUnlock()
		if err != nil {
			t.Fatalf("clean maintenance: %v", err)
		}
	case <-time.After(time.Second):
		shardEngine.lifecycle.RUnlock()
		<-result
		t.Fatal("clean maintenance waited for exclusive recovery")
	}
	if recoveries.Load() != 0 {
		t.Fatalf("clean maintenance ran recovery %d times", recoveries.Load())
	}
}

func TestMaintenanceDetectsRecoveryWork(t *testing.T) {
	for _, kind := range []string{"root", "quarantine"} {
		t.Run(kind, func(t *testing.T) { testMaintenanceDetectsRecoveryWork(t, kind) })
	}
}

func testMaintenanceDetectsRecoveryWork(t *testing.T, kind string) {
	engine := openTestEngine(t)
	payload := rootRecordFixturePayload("valid-maintenance")
	key := rootRecordKeyForDestination(t, engine, 1)
	if kind == "root" {
		old := engine.shards[0]
		engine.shards[0] = openStructuralRootRecordShard(t)
		defer func() { engine.shards[0] = old }()
	} else {
		putRootRecordQuarantine(
			t,
			engine.shards[0],
			rootRecord{key: key, stored: encodeValue(payload)},
		)
	}
	engine.lifecycle.RLock()
	result := make(chan error, 1)
	go func() {
		_, err := engine.Compact(t.Context())
		result <- err
	}()
	select {
	case err := <-result:
		engine.lifecycle.RUnlock()
		t.Fatalf("recovery entered while lifecycle was shared: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	engine.lifecycle.RUnlock()
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("recover maintenance: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("recovery did not finish after lifecycle release")
	}
	if kind == "root" {
		assertRootRecordCount(t, engine.shards[0], 0)
	}
}

type recoveryWaitContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (ctx *recoveryWaitContext) Done() <-chan struct{} {
	ctx.once.Do(func() { close(ctx.waiting) })
	return ctx.Context.Done()
}

func TestRecoveryPrecheckRespectsLifecycleCancellation(t *testing.T) {
	e := &engine{}
	e.lifecycle.Lock()
	ctx, cancel := context.WithCancel(t.Context())
	waiting := make(chan struct{})
	observed := &lifecycleWaitContext{Context: ctx, engine: e, waiting: waiting}
	result := make(chan error, 1)
	go func() { result <- e.recoverBeforeMaintenance(observed) }()
	select {
	case <-waiting:
	case err := <-result:
		cancel()
		e.lifecycle.Unlock()
		t.Fatalf("recovery precheck did not wait: %v", err)
	case <-time.After(time.Second):
		cancel()
		e.lifecycle.Unlock()
		<-result
		t.Fatal("recovery precheck did not reach lifecycle admission")
	}
	cancel()
	if err := receiveOutcome(t, result); !errors.Is(err, context.Canceled) {
		e.lifecycle.Unlock()
		t.Fatalf("recovery precheck cancellation = %v", err)
	}
	e.lifecycle.Unlock()
	if err := e.recoverBeforeMaintenance(t.Context()); err != nil {
		t.Fatalf("recovery precheck after release: %v", err)
	}
}

func TestRecoveryExclusionCancellationKeepsPendingRecords(t *testing.T) {
	e := openTestEngine(t)
	payload := rootRecordFixturePayload("valid-pending")
	key := rootRecordKeyForDestination(t, e, 2)
	e.rootRecordRecovery = recognizedRootRecordRecovery(payload)
	putRootRecordQuarantine(t, e.shards[0], rootRecord{key: key, stored: encodeValue(payload)})
	e.lifecycle.RLock()
	ctx, cancel := context.WithCancel(t.Context())
	waiting := make(chan struct{})
	observed := &recoveryWaitContext{Context: ctx, waiting: waiting}
	result := make(chan error, 1)
	go func() { result <- e.recoverBeforeMaintenance(observed) }()
	select {
	case <-waiting:
	case err := <-result:
		cancel()
		e.lifecycle.RUnlock()
		t.Fatalf("recovery returned before exclusion: %v", err)
	case <-time.After(time.Second):
		cancel()
		e.lifecycle.RUnlock()
		<-result
		t.Fatal("recovery did not request exclusion")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("recovery error = %v", err)
		}
	case <-time.After(time.Second):
		e.lifecycle.RUnlock()
		<-result
		t.Fatal("recovery did not cancel while excluded")
	}
	e.lifecycle.RUnlock()
	if needed, err := e.hasRootRecordRecoveryWork(t.Context()); err != nil || !needed {
		t.Fatalf("pending recovery = %t, %v", needed, err)
	}
	if err := e.recoverBeforeMaintenance(t.Context()); err != nil {
		t.Fatalf("recovery after release: %v", err)
	}
	if needed, err := e.hasRootRecordRecoveryWork(t.Context()); err != nil || needed {
		t.Fatalf("completed recovery = %t, %v", needed, err)
	}
}

func TestMaintenanceStopsWhenRecoveryCompletesAfterCancellation(t *testing.T) {
	for _, operation := range []string{"compact", "split"} {
		t.Run(operation, func(t *testing.T) { testMaintenanceRecoveryCancellation(t, operation) })
	}
}

func testMaintenanceRecoveryCancellation(t *testing.T, operation string) {
	e := openTestEngine(t)
	payload := rootRecordFixturePayload("valid-completed")
	key := rootRecordKeyForDestination(t, e, 1)
	e.rootRecordRecovery = recognizedRootRecordRecovery(payload)
	putRootRecordQuarantine(t, e.shards[0], rootRecord{key: key, stored: encodeValue(payload)})
	manifest, source := maintenanceLayout(t, e)
	ctx, cancel := context.WithCancel(t.Context())
	savedDelete := deleteRootRecordQuarantine
	deleteRootRecordQuarantine = func(bucket *bolt.Bucket, identity []byte) error {
		err := savedDelete(bucket, identity)
		cancel()
		return err
	}
	t.Cleanup(func() { deleteRootRecordQuarantine = savedDelete })
	var err error
	if operation == "compact" {
		_, err = e.Compact(ctx)
	} else {
		_, err = e.SplitStep(ctx)
	}
	deleteRootRecordQuarantine = savedDelete
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("maintenance after recovery cancellation = %v", err)
	}
	assertCancelledMaintenanceLayout(t, e, manifest, source)
	if needed, err := e.hasRootRecordRecoveryWork(t.Context()); err != nil || needed {
		t.Fatalf("completed recovery = %t, %v", needed, err)
	}
	if err := e.View(t.Context(), func(tx vault.EngineTxn) error {
		if got := tx.Bucket(testBucket).Get(key); !bytes.Equal(got, payload) {
			return fmt.Errorf("recovered value = %q", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRecoveryExclusionWaitsAheadOfNewReaders(t *testing.T) {
	e := &engine{}
	e.lifecycle.RLock()
	defer e.lifecycle.RUnlock()
	e.lifecycle.RLock()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	recovery := make(chan error, 1)
	release := make(chan struct{})
	go func() {
		err := e.acquireRecoveryExclusion(ctx)
		recovery <- err
		if err == nil {
			<-release
			e.lifecycle.Unlock()
		}
	}()

	deadline := time.Now().Add(time.Second)
	for e.lifecycle.TryRLock() {
		e.lifecycle.RUnlock()
		if time.Now().After(deadline) {
			cancel()
			<-recovery
			e.lifecycle.RUnlock()
			t.Fatal("recovery did not block later readers")
		}
		runtime.Gosched()
	}
	reader := make(chan struct{})
	started := make(chan struct{})
	go func() {
		close(started)
		e.lifecycle.RLock()
		close(reader)
		e.lifecycle.RUnlock()
	}()
	<-started
	e.lifecycle.RUnlock()
	select {
	case <-reader:
		cancel()
		if err := <-recovery; err == nil {
			close(release)
		}
		t.Fatal("later reader entered before recovery")
	case err := <-recovery:
		if err == nil {
			close(release)
		}
		t.Fatalf("recovery entered before both readers left: %v", err)
	default:
	}
	e.lifecycle.RUnlock()
	if err := receiveOutcome(t, recovery); err != nil {
		e.lifecycle.RLock()
		t.Fatalf("recovery exclusion = %v", err)
	}
	select {
	case <-reader:
		close(release)
		e.lifecycle.RLock()
		t.Fatal("later reader entered during recovery")
	default:
	}
	close(release)
	select {
	case <-reader:
	case <-time.After(time.Second):
		e.lifecycle.RLock()
		t.Fatal("later reader did not enter after recovery")
	}
	e.lifecycle.RLock()
}

func TestRecoveryExclusionCancellationJoinsWaitingWriter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := &engine{}
		e.lifecycle.RLock()
		ctx, cancel := context.WithCancel(t.Context())
		waiting := make(chan struct{})
		observed := &recoveryWaitContext{Context: ctx, waiting: waiting}
		result := make(chan error, 1)
		go func() { result <- e.acquireRecoveryExclusion(observed) }()
		<-waiting
		cancel()
		if err := receiveOutcome(t, result); !errors.Is(err, context.Canceled) {
			e.lifecycle.RUnlock()
			t.Fatalf("cancelled recovery exclusion = %v", err)
		}
		e.lifecycle.RUnlock()
		synctest.Wait()
		if !e.lifecycle.TryRLock() {
			t.Fatal("reader remained blocked after cancelled writer exited")
		}
		e.lifecycle.RUnlock()
	})
}

func TestRecoveryExclusionReleasesLockWhenCancelled(t *testing.T) {
	e := &engine{}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := e.acquireRecoveryExclusion(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled exclusion = %v", err)
	}
	if !e.lifecycle.TryLock() {
		t.Fatal("cancelled exclusion retained the lifecycle lock")
	}
	e.lifecycle.Unlock()
	if err := e.acquireRecoveryExclusion(t.Context()); err != nil {
		t.Fatalf("exclusion after cancellation: %v", err)
	}
	e.lifecycle.Unlock()
}

func TestSyncShardsWaitsForRecoveryExclusion(t *testing.T) {
	e := openTestEngine(t)
	e.lifecycle.Lock()
	ctx, cancel := context.WithCancel(t.Context())
	waiting := make(chan struct{})
	observed := &lifecycleWaitContext{Context: ctx, engine: e, waiting: waiting}
	result := make(chan error, 1)
	go func() { result <- e.SyncShards(observed) }()
	select {
	case <-waiting:
	case err := <-result:
		cancel()
		e.lifecycle.Unlock()
		t.Fatalf("sync did not wait for recovery: %v", err)
	case <-time.After(time.Second):
		cancel()
		e.lifecycle.Unlock()
		<-result
		t.Fatal("sync did not request lifecycle admission")
	}
	cancel()
	if err := receiveOutcome(t, result); !errors.Is(err, context.Canceled) {
		e.lifecycle.Unlock()
		t.Fatalf("sync cancellation = %v", err)
	}
	e.lifecycle.Unlock()
	savedPause := pauseBetweenShardSyncs
	pauseBetweenShardSyncs = func(context.Context, time.Duration) error { return nil }
	t.Cleanup(func() { pauseBetweenShardSyncs = savedPause })
	if err := e.SyncShards(t.Context()); err != nil {
		t.Fatalf("sync after recovery: %v", err)
	}
}

func TestRecoveryExcludesWriterDelete(t *testing.T) {
	engine := openTestEngine(t)
	payload := rootRecordFixturePayload("valid-delete")
	key := rootRecordKeyForDestination(t, engine, 1)
	engine.rootRecordRecovery = recognizedRootRecordRecovery(payload)
	putRootRecordQuarantine(t, engine.shards[0], rootRecord{key: key, stored: encodeValue(payload)})
	entered := make(chan struct{})
	resume := make(chan struct{})
	realDelete := deleteRootRecordQuarantine
	deleteRootRecordQuarantine = func(bucket *bolt.Bucket, identity []byte) error {
		close(entered)
		<-resume
		return realDelete(bucket, identity)
	}
	t.Cleanup(func() { deleteRootRecordQuarantine = realDelete })
	maintenance := make(chan error, 1)
	go func() {
		_, err := engine.Compact(t.Context())
		maintenance <- err
	}()
	select {
	case <-entered:
	case err := <-maintenance:
		t.Fatalf("recovery did not reach release: %v", err)
	case <-time.After(time.Second):
		t.Fatal("recovery did not reach release")
	}
	var called atomic.Bool
	deleted := make(chan error, 1)
	go func() {
		deleted <- engine.Update(t.Context(), func(tx vault.EngineTxn) error {
			called.Store(true)
			return tx.Bucket(testBucket).Delete(key)
		})
	}()
	select {
	case err := <-deleted:
		close(resume)
		<-maintenance
		t.Fatalf("writer entered during recovery: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if called.Load() {
		close(resume)
		<-maintenance
		<-deleted
		t.Fatal("writer callback entered during recovery")
	}
	close(resume)
	if err := <-maintenance; err != nil {
		t.Fatalf("recovery: %v", err)
	}
	if err := <-deleted; err != nil {
		t.Fatalf("delete recovered record: %v", err)
	}
	if _, err := engine.Compact(t.Context()); err != nil {
		t.Fatalf("second maintenance: %v", err)
	}
	if err := engine.View(context.Background(), func(tx vault.EngineTxn) error {
		if value := tx.Bucket(testBucket).Get(key); value != nil {
			return fmt.Errorf("deleted record returned: %q", value)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	assertQuarantinedKeys(t, engine)
}

func TestRegisterRefusesRootRecordEvidenceBuckets(t *testing.T) {
	storage, _ := openTestVault(t)
	for _, name := range []vault.Name{rootRecordQuarantineBucket, rootRecordConflictBucket} {
		_, err := vault.Register[string](storage, name, stringCodec{})
		var reserved *ReservedBucketNameError
		if !errors.As(err, &reserved) || reserved.Name != name {
			t.Fatalf("reserved registration %s error = %v", name, err)
		}
	}
	if _, err := vault.Register[string](storage, "ordinary-collection", stringCodec{}); err != nil {
		t.Fatalf("normal registration: %v", err)
	}
}

func TestDirectTransactionRefusesQuarantineWrites(t *testing.T) {
	engine := openTestEngine(t)
	key := keyForShard(t, engine, 0)
	database := engine.shards[engine.route(vault.Name(rootRecordQuarantineBucket), key)]
	if err := database.Update(func(tx *bolt.Tx) error {
		bucket, err := tx.CreateBucketIfNotExists([]byte(rootRecordQuarantineBucket))
		if err != nil {
			return fmt.Errorf("create quarantine bucket: %w", err)
		}
		return bucket.Put([]byte(key), []byte("existing"))
	}); err != nil {
		t.Fatal(err)
	}
	err := engine.Update(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket(vault.Name(rootRecordQuarantineBucket)).Put(key, []byte("not quarantine"))
	})
	var reserved *ReservedBucketNameError
	if !errors.As(err, &reserved) {
		t.Fatalf("quarantine write error = %v", err)
	}
	if err := database.View(func(tx *bolt.Tx) error {
		value := tx.Bucket([]byte(rootRecordQuarantineBucket)).Get([]byte(key))
		if !bytes.Equal(value, []byte("existing")) {
			return fmt.Errorf("quarantine value = %q", value)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := engine.Update(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket(testBucket).Put(key, []byte("ordinary"))
	}); err != nil {
		t.Fatalf("ordinary write: %v", err)
	}
}

func TestOrdinaryBucketWritesDoNotCreateRootRecords(t *testing.T) {
	engine := openTestEngine(t)
	key := vault.Key("root-boundary")
	if err := engine.Update(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket(testBucket).Put(key, []byte("value"))
	}); err != nil {
		t.Fatal(err)
	}
	for _, database := range engine.shards {
		records, err := readRootRecords(database)
		if err != nil || len(records) != 0 {
			t.Fatalf("root records = %d, %v", len(records), err)
		}
	}
	if err := engine.View(t.Context(), func(tx vault.EngineTxn) error {
		if got := tx.Bucket(testBucket).Get(key); !bytes.Equal(got, []byte("value")) {
			return errors.New("ordinary bucket write is absent")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

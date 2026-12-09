package shardvault

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestShardMaintenanceLeavesOtherShardsAvailable(t *testing.T) {
	for _, maintenance := range []string{"split", "compaction"} {
		t.Run(maintenance, func(t *testing.T) { testShardMaintenanceAvailability(t, maintenance) })
	}
}

func testShardMaintenanceAvailability(t *testing.T, maintenance string) {
	e := openTestEngine(t)
	defer swapCompactMinBytes(0)()
	if maintenance == "compaction" {
		populateCompactableShard(t, e, 0)
	}
	sourceKey := keyForShard(t, e, 0)
	otherKey := keyForShard(t, e, 1)
	if err := e.Update(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket(testBucket).Put(sourceKey, []byte("before"))
	}); err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{})
	resume := make(chan struct{})
	savedOpen := openBolt
	openBolt = func(path string, mode os.FileMode, options *bolt.Options) (*bolt.DB, error) {
		suffix := splittingSuffix
		if maintenance == "compaction" {
			suffix = compactingSuffix
		}
		if strings.HasSuffix(path, suffix) && options.InitialMmapSize == 0 {
			close(started)
			<-resume
		}
		return savedOpen(path, mode, options)
	}
	t.Cleanup(func() { openBolt = savedOpen })
	result := make(chan error, 1)
	go func() {
		if maintenance == "split" {
			_, err := e.SplitStep(context.Background())
			result <- err
			return
		}
		_, _, err := e.compactShard(context.Background(), 0)
		result <- err
	}()
	select {
	case <-started:
	case err := <-result:
		t.Fatalf("maintenance did not begin copy: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("maintenance did not begin copy")
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	otherErr := e.Update(ctx, func(tx vault.EngineTxn) error {
		return tx.Bucket(testBucket).Put(otherKey, []byte("other"))
	})
	readErr := e.View(ctx, func(tx vault.EngineTxn) error {
		if string(tx.Bucket(testBucket).Get(otherKey)) != "other" {
			return errors.New("unrelated value missing")
		}
		return nil
	})
	close(resume)
	maintenanceErr := <-result
	if otherErr != nil {
		t.Errorf("unrelated shard write: %v", otherErr)
	}
	if readErr != nil {
		t.Errorf("unrelated shard read: %v", readErr)
	}
	if maintenanceErr != nil {
		t.Fatalf("maintenance: %v", maintenanceErr)
	}
	if err := e.View(t.Context(), func(tx vault.EngineTxn) error {
		if string(tx.Bucket(testBucket).Get(sourceKey)) != "before" {
			return errors.New("source value changed")
		}
		if string(tx.Bucket(testBucket).Get(otherKey)) != "other" {
			return errors.New("unrelated value missing")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

type splitPrecheckContext struct {
	context.Context
	calls   atomic.Int32
	pauseAt int32
	paused  chan struct{}
	resume  chan struct{}
}

func (ctx *splitPrecheckContext) Err() error {
	if ctx.calls.Add(1) == ctx.pauseAt {
		close(ctx.paused)
		<-ctx.resume
	}
	if err := ctx.Context.Err(); err != nil {
		return fmt.Errorf("split precheck: %w", err)
	}
	return nil
}

func TestSplitRefusesFailureLatchedAfterRecoveryPrecheck(t *testing.T) {
	e := openTestEngine(t)
	key := keyForShard(t, e, 0)
	other := keyForShard(t, e, 1)
	if err := e.Update(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket(testBucket).Put(key, []byte("retained"))
	}); err != nil {
		t.Fatal(err)
	}
	manifest, source := maintenanceLayout(t, e)
	probe := &cancellationRaceContext{Context: context.Background(), cancelAt: 1 << 30}
	if err := e.recoverBeforeMaintenance(probe); err != nil {
		t.Fatal(err)
	}
	ctx := &splitPrecheckContext{
		Context: t.Context(), pauseAt: probe.calls.Load() + 1,
		paused: make(chan struct{}), resume: make(chan struct{}),
	}
	result := make(chan error, 1)
	go func() {
		_, err := e.SplitStep(ctx)
		result <- err
	}()
	select {
	case <-ctx.paused:
	case err := <-result:
		t.Fatalf("split did not pause after precheck: %v", err)
	case <-time.After(time.Second):
		close(ctx.resume)
		<-result
		t.Fatal("split did not reach lifecycle admission")
	}
	failure := errors.New("extension close refused")
	savedClose := closeDB
	sourceDB := e.shards[0]
	closeDB = func(database *bolt.DB) error {
		if database == sourceDB {
			return failure
		}
		return savedClose(database)
	}
	err := e.extendShardMapping(t.Context(), 0)
	closeDB = savedClose
	close(ctx.resume)
	if !errors.Is(err, failure) {
		t.Fatalf("extension failure = %v", err)
	}
	if err := receiveOutcome(t, result); !errors.Is(err, failure) {
		t.Fatalf("split failure = %v", err)
	}
	assertCancelledMaintenanceLayout(t, e, manifest, source)
	if err := e.View(t.Context(), func(tx vault.EngineTxn) error {
		_ = tx.Bucket(testBucket).Get(key)
		return nil
	}); !errors.Is(err, failure) {
		t.Fatalf("source access = %v", err)
	}
	if err := e.Update(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket(testBucket).Put(other, []byte("available"))
	}); err != nil {
		t.Fatalf("unrelated shard: %v", err)
	}
}

func TestWaitingReaderRevalidatesRouteAfterSplit(t *testing.T) {
	e := openTestEngine(t)
	key := movingKeyForSplit(t, e)
	if err := e.Update(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket(testBucket).Put(key, []byte("before"))
	}); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	resume := make(chan struct{})
	original := openBolt
	openBolt = func(path string, mode os.FileMode, options *bolt.Options) (*bolt.DB, error) {
		if strings.HasSuffix(path, splittingSuffix) && options.InitialMmapSize == 0 {
			close(started)
			<-resume
		}
		return original(path, mode, options)
	}
	t.Cleanup(func() { openBolt = original })
	maintenance := make(chan error, 1)
	go func() {
		_, err := e.SplitStep(t.Context())
		maintenance <- err
	}()
	select {
	case <-started:
	case err := <-maintenance:
		t.Fatalf("split did not begin copy: %v", err)
	case <-time.After(time.Second):
		t.Fatal("split did not begin copy")
	}
	waiting := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		ctx := &leaseWaitContext{Context: t.Context(), engine: e, waiting: waiting}
		result <- e.View(ctx, func(tx vault.EngineTxn) error {
			if string(tx.Bucket(testBucket).Get(key)) != "before" {
				return errors.New("moved value missing")
			}
			return nil
		})
	}()
	select {
	case <-waiting:
	case err := <-result:
		close(resume)
		<-maintenance
		t.Fatalf("reader did not wait for the source: %v", err)
	case <-time.After(time.Second):
		close(resume)
		<-maintenance
		<-result
		t.Fatal("reader did not wait for the source")
	}
	close(resume)
	select {
	case err := <-maintenance:
		if err != nil {
			t.Fatalf("split: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("split could not publish while the reader waited")
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("reader after split: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("reader did not finish after publication")
	}
	if got := e.route(testBucket, key); got != 8 {
		t.Fatalf("moved key routes to shard %d", got)
	}
}

func TestWaitingWriterRevalidatesRouteAfterSplit(t *testing.T) {
	e := openTestEngine(t)
	key := movingKeyForSplit(t, e)
	if err := e.Update(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket(testBucket).Put(key, []byte("before"))
	}); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	resume := make(chan struct{})
	savedOpen := openBolt
	openBolt = func(path string, mode os.FileMode, options *bolt.Options) (*bolt.DB, error) {
		if strings.HasSuffix(path, splittingSuffix) && options.InitialMmapSize == 0 {
			close(started)
			<-resume
		}
		return savedOpen(path, mode, options)
	}
	t.Cleanup(func() { openBolt = savedOpen })
	maintenance := make(chan error, 1)
	go func() {
		_, err := e.SplitStep(t.Context())
		maintenance <- err
	}()
	select {
	case <-started:
	case err := <-maintenance:
		t.Fatalf("split did not begin copy: %v", err)
	case <-time.After(time.Second):
		t.Fatal("split did not begin copy")
	}
	waiting := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		ctx := &leaseWaitContext{Context: t.Context(), engine: e, waiting: waiting}
		result <- e.Update(ctx, func(tx vault.EngineTxn) error {
			return tx.Bucket(testBucket).Put(key, []byte("after"))
		})
	}()
	select {
	case <-waiting:
	case err := <-result:
		close(resume)
		<-maintenance
		t.Fatalf("writer did not wait for the source: %v", err)
	case <-time.After(time.Second):
		close(resume)
		<-maintenance
		<-result
		t.Fatal("writer did not wait for the source")
	}
	close(resume)
	if err := receiveOutcome(t, maintenance); err != nil {
		t.Fatalf("split: %v", err)
	}
	if err := receiveOutcome(t, result); err != nil {
		t.Fatalf("writer after split: %v", err)
	}
	if got := e.route(testBucket, key); got != 8 {
		t.Fatalf("moved key routes to shard %d", got)
	}
	if err := e.View(t.Context(), func(tx vault.EngineTxn) error {
		if got := tx.Bucket(testBucket).Get(key); string(got) != "after" {
			return fmt.Errorf("moved value = %q", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func movingKeyForSplit(t *testing.T, e *engine) vault.Key {
	t.Helper()
	for index := 0; index < 10000; index++ {
		candidate := vault.Key(fmt.Sprintf("moving-%d", index))
		if e.route(testBucket, candidate) == 0 &&
			movesTo(testBucket, candidate, e.level, len(e.shards)) {
			return candidate
		}
	}
	t.Fatal("no moving key found")
	return nil
}

type leaseWaitContext struct {
	context.Context
	engine  *engine
	waiting chan struct{}
	once    sync.Once
}

func (ctx *leaseWaitContext) Done() <-chan struct{} {
	ctx.engine.shardLeases.lock.Lock()
	held := ctx.engine.shardLeases.shards[0].exclusive
	ctx.engine.shardLeases.lock.Unlock()
	if held {
		ctx.once.Do(func() { close(ctx.waiting) })
	}
	return ctx.Context.Done()
}

func TestMaintenanceWaitCancelsBeforeClose(t *testing.T) {
	for _, operation := range []string{"compact", "split"} {
		t.Run(operation, func(t *testing.T) { testMaintenanceWaitCancellation(t, operation) })
	}
}

func testMaintenanceWaitCancellation(t *testing.T, operation string) {
	engine := openTestEngine(t)
	beforeManifest, beforeSource := maintenanceLayout(t, engine)
	key := keyForShard(t, engine, 0)
	held := make(chan struct{})
	release := make(chan struct{})
	reader := make(chan error, 1)
	go func() {
		reader <- engine.View(t.Context(), func(tx vault.EngineTxn) error {
			_ = tx.Bucket(testBucket).Get(key)
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	ctx, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() {
		if operation == "compact" {
			_, err := engine.Compact(ctx)
			result <- err
			return
		}
		_, err := engine.SplitStep(ctx)
		result <- err
	}()
	deadline := time.Now().Add(time.Second)
	for {
		engine.shardLeases.lock.Lock()
		pending := len(engine.shardLeases.shards[0].intents) > 0
		engine.shardLeases.lock.Unlock()
		if pending {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			close(release)
			<-reader
			<-result
			t.Fatal("maintenance did not request the source lease")
		}
		time.Sleep(time.Millisecond)
	}
	closed := make(chan error, 1)
	closing := make(chan struct{})
	go func() {
		close(closing)
		closed <- engine.Close()
	}()
	<-closing
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("maintenance error = %v, want cancellation", err)
		}
	case <-time.After(time.Second):
		close(release)
		<-reader
		<-result
		<-closed
		t.Fatal("maintenance did not cancel while the reader held the shard")
	}
	assertCancelledMaintenanceLayout(t, engine, beforeManifest, beforeSource)
	close(release)
	if err := <-reader; err != nil {
		t.Fatalf("reader: %v", err)
	}
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("close: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("close waited after maintenance cancellation")
	}
}

func maintenanceLayout(t *testing.T, e *engine) ([]byte, os.FileInfo) {
	t.Helper()
	manifest, err := os.ReadFile(filepath.Join(e.dir, manifestName))
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.Stat(shardPath(e.dir, 0))
	if err != nil {
		t.Fatal(err)
	}
	return manifest, source
}

func assertCancelledMaintenanceLayout(
	t *testing.T,
	e *engine,
	manifest []byte,
	source os.FileInfo,
) {
	t.Helper()
	afterManifest, err := os.ReadFile(filepath.Join(e.dir, manifestName))
	if err != nil || !bytes.Equal(manifest, afterManifest) {
		t.Errorf("manifest changed after cancellation: %v", err)
	}
	afterSource, err := os.Stat(shardPath(e.dir, 0))
	if err != nil || !os.SameFile(source, afterSource) {
		t.Errorf("source changed after cancellation: %v", err)
	}
	if len(e.shards) != 8 || e.level != 3 || e.split != 0 {
		t.Errorf("layout changed after cancellation: %d/%d/%d", e.level, e.split, len(e.shards))
	}
	for _, path := range []string{shardPath(e.dir, 0) + compactingSuffix, shardPath(e.dir, 8)} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("unexpected maintenance file %s: %v", path, err)
		}
	}
}

type lifecycleWaitContext struct {
	context.Context
	engine  *engine
	waiting chan struct{}
	once    sync.Once
}

func (ctx *lifecycleWaitContext) Err() error {
	if ctx.engine.lifecycle.TryRLock() {
		ctx.engine.lifecycle.RUnlock()
	} else {
		ctx.once.Do(func() { close(ctx.waiting) })
	}
	if err := ctx.Context.Err(); err != nil {
		return fmt.Errorf("lifecycle wait: %w", err)
	}
	return nil
}

func TestTransactionAdmissionWaitsForRecoveryExclusion(t *testing.T) {
	for _, operation := range []string{"view", "update"} {
		t.Run(operation, func(t *testing.T) { testTransactionRecoveryExclusion(t, operation) })
	}
}

func testTransactionRecoveryExclusion(t *testing.T, operation string) {
	e := openTestEngine(t)
	key := keyForShard(t, e, 0)
	e.lifecycle.Lock()
	ctx, cancel := context.WithCancel(t.Context())
	waiting := make(chan struct{})
	observed := &lifecycleWaitContext{Context: ctx, engine: e, waiting: waiting}
	called := make(chan struct{}, 1)
	result := make(chan error, 1)
	go func() {
		if operation == "view" {
			result <- e.View(observed, func(vault.EngineTxn) error {
				called <- struct{}{}
				return nil
			})
			return
		}
		result <- e.Update(observed, func(tx vault.EngineTxn) error {
			called <- struct{}{}
			return tx.Bucket(testBucket).Put(key, []byte("written"))
		})
	}()
	select {
	case <-waiting:
	case err := <-result:
		cancel()
		e.lifecycle.Unlock()
		t.Fatalf("transaction did not wait for exclusion: %v", err)
	case <-time.After(time.Second):
		cancel()
		e.lifecycle.Unlock()
		<-result
		t.Fatal("transaction did not reach lifecycle admission")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("admission error = %v, want cancellation", err)
		}
	case <-time.After(time.Second):
		e.lifecycle.Unlock()
		<-result
		t.Fatal("transaction did not cancel during recovery exclusion")
	}
	e.lifecycle.Unlock()
	assertTransactionAfterRecoveryExclusion(t, e, key, called)
}

func assertTransactionAfterRecoveryExclusion(
	t *testing.T,
	e *engine,
	key vault.Key,
	called <-chan struct{},
) {
	t.Helper()
	select {
	case <-called:
		t.Fatal("cancelled transaction invoked its callback")
	default:
	}
	if err := e.Update(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket(testBucket).Put(key, []byte("accepted"))
	}); err != nil {
		t.Fatalf("transaction after exclusion: %v", err)
	}
	if err := e.View(t.Context(), func(tx vault.EngineTxn) error {
		if string(tx.Bucket(testBucket).Get(key)) != "accepted" {
			return errors.New("accepted value is absent")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestWriterWaitsForMaintenanceLease(t *testing.T) {
	for _, cancelWait := range []bool{false, true} {
		name := "release"
		if cancelWait {
			name = "cancel"
		}
		t.Run(name, func(t *testing.T) { testWriterMaintenanceWait(t, cancelWait) })
	}
}

func testWriterMaintenanceWait(t *testing.T, cancelWait bool) {
	e := openTestEngine(t)
	key := keyForShard(t, e, 0)
	intent := e.shardLeases.intent(0)
	if err := e.shardLeases.acquireExclusive(t.Context(), 0, intent); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	waiting := make(chan struct{})
	observed := &leaseWaitContext{Context: ctx, engine: e, waiting: waiting}
	result := make(chan error, 1)
	go func() {
		result <- e.Update(observed, func(tx vault.EngineTxn) error {
			return tx.Bucket(testBucket).Put(key, []byte("written"))
		})
	}()
	select {
	case <-waiting:
	case err := <-result:
		e.shardLeases.releaseExclusive(0, intent)
		t.Fatalf("writer did not wait: %v", err)
	case <-time.After(time.Second):
		cancel()
		e.shardLeases.releaseExclusive(0, intent)
		<-result
		t.Fatal("writer did not reach the lease wait")
	}
	if cancelWait {
		cancel()
		select {
		case err := <-result:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("writer error = %v, want cancellation", err)
			}
		case <-time.After(time.Second):
			e.shardLeases.releaseExclusive(0, intent)
			<-result
			t.Fatal("writer did not cancel while maintenance held the lease")
		}
		e.shardLeases.releaseExclusive(0, intent)
	} else {
		e.shardLeases.releaseExclusive(0, intent)
		select {
		case err := <-result:
			if err != nil {
				t.Fatalf("writer after release: %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("writer did not finish after lease release")
		}
	}
	if err := e.View(t.Context(), func(tx vault.EngineTxn) error {
		got := tx.Bucket(testBucket).Get(key)
		if cancelWait && got != nil || !cancelWait && string(got) != "written" {
			return fmt.Errorf("stored value = %q", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestShardSetReadsWaitForMaintenanceLease(t *testing.T) {
	operations := []struct {
		name string
		read func(context.Context, *engine, vault.Key) error
	}{
		{"last key", readMaintenanceLastKey},
		{"page", readMaintenancePage},
		{"presence", func(ctx context.Context, e *engine, _ vault.Key) error {
			present, err := e.BucketProvisioned(ctx, testBucket)
			if err == nil && !present {
				return errors.New("provisioned bucket is absent")
			}
			return err
		}},
		{"values", readMaintenanceValues},
		{"length changes", readMaintenanceLengthChanges},
		{"scan", readMaintenanceScan},
	}
	for _, operation := range operations {
		t.Run(operation.name, func(t *testing.T) {
			testShardSetMaintenanceWait(t, operation.read)
		})
	}
}

func TestBatchReadsOnlyLeaseTouchedShards(t *testing.T) {
	e := openTestEngine(t)
	heldKey := keyForShard(t, e, 0)
	otherKey := keyForShard(t, e, 1)
	if err := e.Update(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket(testBucket).Put(otherKey, []byte("available"))
	}); err != nil {
		t.Fatal(err)
	}
	intent := e.shardLeases.intent(0)
	if err := e.shardLeases.acquireExclusive(t.Context(), 0, intent); err != nil {
		t.Fatal(err)
	}
	held := true
	defer func() {
		if held {
			e.shardLeases.releaseExclusive(0, intent)
		}
	}()

	for _, presence := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		unrelated := make(chan error, 1)
		go func() { unrelated <- readBatchKey(ctx, e, otherKey, presence, "available") }()
		var err error
		select {
		case err = <-unrelated:
		case <-ctx.Done():
			e.shardLeases.releaseExclusive(0, intent)
			held = false
			err = <-unrelated
			cancel()
			t.Fatalf("unrelated batch waited for held shard: %v", err)
		}
		cancel()
		if err != nil {
			t.Fatalf("unrelated batch presence=%t: %v", presence, err)
		}

		batchCtx, cancel := context.WithCancel(t.Context())
		waiting := make(chan struct{})
		observed := &leaseWaitContext{Context: batchCtx, engine: e, waiting: waiting}
		result := make(chan error, 1)
		go func() { result <- readBatchKey(observed, e, heldKey, presence, "") }()
		select {
		case <-waiting:
		case err := <-result:
			cancel()
			t.Fatalf("held batch did not wait: %v", err)
		case <-time.After(time.Second):
			cancel()
			e.shardLeases.releaseExclusive(0, intent)
			held = false
			<-result
			t.Fatal("held batch did not reach lease wait")
		}
		cancel()
		select {
		case err := <-result:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("held batch cancellation = %v", err)
			}
		case <-time.After(time.Second):
			e.shardLeases.releaseExclusive(0, intent)
			held = false
			<-result
			t.Fatal("batch did not cancel while the shard was held")
		}
	}
	e.shardLeases.releaseExclusive(0, intent)
	held = false
	if err := readBatchKey(t.Context(), e, heldKey, false, ""); err != nil {
		t.Fatalf("held batch after release: %v", err)
	}
}

func TestWritableBatchWaitHonorsBatchContext(t *testing.T) {
	for _, contended := range []bool{false, true} {
		mode := "concurrent"
		if contended {
			mode = "contended"
		}
		for _, presence := range []bool{false, true} {
			name := mode + "/values"
			if presence {
				name = mode + "/presence"
			}
			t.Run(
				name,
				func(t *testing.T) { testWritableBatchCancellation(t, presence, contended) },
			)
		}
	}
}

func testWritableBatchCancellation(t *testing.T, presence, contended bool) {
	e := openTestEngine(t)
	heldKey := keyForShard(t, e, 0)
	otherKey := keyForShard(t, e, 1)
	if err := e.Update(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket(testBucket).Put(otherKey, []byte("initial"))
	}); err != nil {
		t.Fatal(err)
	}
	intent := e.shardLeases.intent(0)
	if err := e.shardLeases.acquireExclusive(t.Context(), 0, intent); err != nil {
		t.Fatal(err)
	}
	held := true
	defer func() {
		if held {
			e.shardLeases.releaseExclusive(0, intent)
		}
	}()
	batchCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	waiting := make(chan struct{})
	transactionCtx := &leaseWaitContext{Context: t.Context(), engine: e, waiting: waiting}
	result := make(chan error, 1)
	update := e.Update
	if contended {
		update = e.updateContended
	}
	go func() {
		result <- update(transactionCtx, func(tx vault.EngineTxn) error {
			if err := tx.Bucket(testBucket).Put(otherKey, []byte("updated")); err != nil {
				return fmt.Errorf("put fixture value: %w", err)
			}
			return readWritableBatch(batchCtx, tx, heldKey, presence)
		})
	}()
	select {
	case <-waiting:
	case err := <-result:
		t.Fatalf("writable batch did not wait: %v", err)
	case <-time.After(time.Second):
		cancel()
		e.shardLeases.releaseExclusive(0, intent)
		held = false
		<-result
		t.Fatal("writable batch did not reach lease wait")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("writable batch cancellation = %v", err)
		}
	case <-time.After(time.Second):
		e.shardLeases.releaseExclusive(0, intent)
		held = false
		<-result
		t.Fatal("writable batch did not cancel while the shard was held")
	}
	if err := e.View(t.Context(), func(tx vault.EngineTxn) error {
		if got := tx.Bucket(testBucket).Get(otherKey); string(got) != "initial" {
			return fmt.Errorf("rolled back value = %q", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	e.shardLeases.releaseExclusive(0, intent)
	held = false
	if err := e.Update(t.Context(), func(tx vault.EngineTxn) error {
		return readWritableBatch(t.Context(), tx, heldKey, presence)
	}); err != nil {
		t.Fatalf("writable batch after release: %v", err)
	}
}

func readWritableBatch(
	ctx context.Context,
	tx vault.EngineTxn,
	key vault.Key,
	presence bool,
) error {
	bucket := tx.Bucket(testBucket).(*shardBucket)
	if presence {
		found, err := bucket.ReadPresence(ctx, []vault.Key{key})
		if err == nil && (len(found) != 1 || found[0]) {
			return fmt.Errorf("presence = %v", found)
		}
		return err
	}
	values, found, err := bucket.ReadValues(ctx, []vault.Key{key})
	if err == nil && (len(values) != 1 || len(found) != 1 || found[0] || values[0] != nil) {
		return fmt.Errorf("values = %q, presence = %v", values, found)
	}
	return err
}

func TestBatchReadsLeaseTouchedShardsInOrder(t *testing.T) {
	e := openTestEngine(t)
	first := keyForShard(t, e, 1)
	last := keyForShard(t, e, 3)
	intent := e.shardLeases.intent(1)
	if err := e.shardLeases.acquireExclusive(t.Context(), 1, intent); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	waiting := make(chan struct{})
	observed := &recoveryWaitContext{Context: ctx, waiting: waiting}
	result := make(chan error, 1)
	go func() {
		result <- e.View(t.Context(), func(tx vault.EngineTxn) error {
			_, err := tx.Bucket(testBucket).(*shardBucket).ReadPresence(observed, []vault.Key{last, first})
			return err
		})
	}()
	select {
	case <-waiting:
	case err := <-result:
		cancel()
		e.shardLeases.releaseExclusive(1, intent)
		t.Fatalf("batch did not wait for first shard: %v", err)
	case <-time.After(time.Second):
		cancel()
		e.shardLeases.releaseExclusive(1, intent)
		<-result
		t.Fatal("batch did not reach first shard")
	}
	e.shardLeases.lock.Lock()
	laterReaders := e.shardLeases.shards[3].readers
	e.shardLeases.lock.Unlock()
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			e.shardLeases.releaseExclusive(1, intent)
			t.Fatalf("batch cancellation = %v", err)
		}
	case <-time.After(time.Second):
		e.shardLeases.releaseExclusive(1, intent)
		<-result
		t.Fatal("batch did not cancel while first shard was held")
	}
	e.shardLeases.releaseExclusive(1, intent)
	if laterReaders != 0 {
		t.Fatalf("later shard had %d readers before first shard admission", laterReaders)
	}
	if err := e.View(t.Context(), func(tx vault.EngineTxn) error {
		found, err := tx.Bucket(testBucket).(*shardBucket).ReadPresence(
			t.Context(),
			[]vault.Key{last, first},
		)
		if err == nil && (len(found) != 2 || found[0] || found[1]) {
			return fmt.Errorf("presence = %v", found)
		}
		return err
	}); err != nil {
		t.Fatalf("batch after release: %v", err)
	}
}

func readBatchKey(
	ctx context.Context,
	e *engine,
	key vault.Key,
	presence bool,
	want string,
) error {
	return e.View(context.Background(), func(tx vault.EngineTxn) error {
		bucket := tx.Bucket(testBucket).(*shardBucket)
		if presence {
			found, err := bucket.ReadPresence(ctx, []vault.Key{key})
			if err == nil && (len(found) != 1 || found[0] != (want != "")) {
				return fmt.Errorf("presence = %v", found)
			}
			return err
		}
		values, found, err := bucket.ReadValues(ctx, []vault.Key{key})
		if err == nil && (len(values) != 1 || len(found) != 1 ||
			found[0] != (want != "") || string(values[0]) != want) {
			return fmt.Errorf("values = %q, presence = %v", values, found)
		}
		return err
	})
}

func TestWaitingBatchRevalidatesRouteAfterSplit(t *testing.T) {
	e := openTestEngine(t)
	key := movingKeyForSplit(t, e)
	if err := e.Update(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket(testBucket).Put(key, []byte("moved"))
	}); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	resume := make(chan struct{})
	original := openBolt
	openBolt = func(path string, mode os.FileMode, options *bolt.Options) (*bolt.DB, error) {
		if strings.HasSuffix(path, splittingSuffix) && options.InitialMmapSize == 0 {
			close(started)
			<-resume
		}
		return original(path, mode, options)
	}
	t.Cleanup(func() { openBolt = original })
	maintenance := make(chan error, 1)
	go func() {
		_, err := e.SplitStep(t.Context())
		maintenance <- err
	}()
	select {
	case <-started:
	case err := <-maintenance:
		t.Fatalf("split did not begin copy: %v", err)
	case <-time.After(time.Second):
		t.Fatal("split did not begin copy")
	}
	waiting := make(chan struct{})
	result := make(chan error, 1)
	ctx := &leaseWaitContext{Context: t.Context(), engine: e, waiting: waiting}
	go func() { result <- readBatchKey(ctx, e, key, false, "moved") }()
	select {
	case <-waiting:
	case err := <-result:
		close(resume)
		<-maintenance
		t.Fatalf("batch did not wait for source: %v", err)
	case <-time.After(time.Second):
		close(resume)
		<-maintenance
		<-result
		t.Fatal("batch did not reach source lease wait")
	}
	close(resume)
	if err := receiveOutcome(t, maintenance); err != nil {
		t.Fatalf("split: %v", err)
	}
	if err := receiveOutcome(t, result); err != nil {
		t.Fatalf("batch after split: %v", err)
	}
	if got := e.route(testBucket, key); got != 8 {
		t.Fatalf("moved key routes to shard %d", got)
	}
}

func readMaintenanceLastKey(ctx context.Context, e *engine, key vault.Key) error {
	return e.View(ctx, func(tx vault.EngineTxn) error {
		got, err := tx.Bucket(testBucket).(*shardBucket).LastKey()
		if err == nil && !bytes.Equal(got, key) {
			return fmt.Errorf("last key = %q", got)
		}
		return err
	})
}

func readMaintenancePage(ctx context.Context, e *engine, key vault.Key) error {
	return e.View(ctx, func(tx vault.EngineTxn) error {
		page, err := tx.Bucket(testBucket).(*shardBucket).ReadPageAfter(nil, 10)
		if err == nil && (len(page.Entries) != 1 || !bytes.Equal(page.Entries[0].Key, key) ||
			string(page.Entries[0].Value) != "value" || page.More) {
			return fmt.Errorf("page = %+v", page)
		}
		return err
	})
}

func readMaintenanceValues(ctx context.Context, e *engine, key vault.Key) error {
	return e.View(ctx, func(tx vault.EngineTxn) error {
		values, found, err := tx.Bucket(testBucket).(*shardBucket).ReadValues(ctx, []vault.Key{key})
		if err == nil && (len(values) != 1 || string(values[0]) != "value" ||
			len(found) != 1 || !found[0]) {
			return fmt.Errorf("values = %q, found = %v", values, found)
		}
		return err
	})
}

func readMaintenanceLengthChanges(ctx context.Context, e *engine, _ vault.Key) error {
	return e.View(ctx, func(tx vault.EngineTxn) error {
		additions, removals, err := tx.(*shardTxn).CollectionLengthChanges(testBucket)
		if err == nil && (additions != 1 || removals != 0) {
			return fmt.Errorf("length changes = %d/%d", additions, removals)
		}
		return err
	})
}

func readMaintenanceScan(ctx context.Context, e *engine, key vault.Key) error {
	return e.View(ctx, func(tx vault.EngineTxn) error {
		seen := false
		err := tx.Bucket(testBucket).Scan(nil, func(got vault.Key, value []byte) (bool, error) {
			if !bytes.Equal(got, key) || string(value) != "value" || seen {
				return false, fmt.Errorf("scan record = %q/%q", got, value)
			}
			seen = true
			return true, nil
		})
		if err != nil {
			return fmt.Errorf("scan records: %w", err)
		}
		if !seen {
			return errors.New("scan record is absent")
		}
		return nil
	})
}

func testShardSetMaintenanceWait(
	t *testing.T,
	read func(context.Context, *engine, vault.Key) error,
) {
	e := openTestEngine(t)
	key := keyForShard(t, e, 0)
	if err := e.Update(t.Context(), func(tx vault.EngineTxn) error {
		if err := tx.Bucket(testBucket).Put(key, []byte("value")); err != nil {
			return fmt.Errorf("put fixture value: %w", err)
		}
		return tx.(*shardTxn).RecordCollectionAddition(testBucket, key)
	}); err != nil {
		t.Fatal(err)
	}
	intent := e.shardLeases.intent(0)
	if err := e.shardLeases.acquireExclusive(t.Context(), 0, intent); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	waiting := make(chan struct{})
	observed := &leaseWaitContext{Context: ctx, engine: e, waiting: waiting}
	result := make(chan error, 1)
	go func() { result <- read(observed, e, key) }()
	select {
	case <-waiting:
		cancel()
	case err := <-result:
		cancel()
		e.shardLeases.releaseExclusive(0, intent)
		t.Fatalf("reader did not wait: %v", err)
	case <-time.After(time.Second):
		cancel()
		e.shardLeases.releaseExclusive(0, intent)
		<-result
		t.Fatal("reader did not reach the lease wait")
	}
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("reader error = %v, want cancellation", err)
		}
	case <-time.After(time.Second):
		e.shardLeases.releaseExclusive(0, intent)
		<-result
		t.Fatal("reader did not cancel while maintenance held the lease")
	}
	e.shardLeases.releaseExclusive(0, intent)
	if err := read(t.Context(), e, key); err != nil {
		t.Fatalf("reader after release: %v", err)
	}
}

func keyForShard(t *testing.T, e *engine, shard int) vault.Key {
	t.Helper()
	for index := 0; index < 10000; index++ {
		key := vault.Key(fmt.Sprintf("scope-%d", index))
		if e.route(testBucket, key) == shard {
			return key
		}
	}
	t.Fatalf("no key for shard %d", shard)
	return nil
}

func populateCompactableShard(t *testing.T, e *engine, shard int) {
	t.Helper()
	db := e.shards[shard]
	if err := db.Update(func(tx *bolt.Tx) error {
		bucket := tx.Bucket([]byte(testBucket))
		for index := range 300 {
			key := []byte(fmt.Sprintf("churn-%04d", index))
			if err := bucket.Put(key, []byte(incompressibleValue(uint64(index)))); err != nil {
				return fmt.Errorf("put churn record: %w", err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		bucket := tx.Bucket([]byte(testBucket))
		for index := range 300 {
			if err := bucket.Delete([]byte(fmt.Sprintf("churn-%04d", index))); err != nil {
				return fmt.Errorf("delete churn record: %w", err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

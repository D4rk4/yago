package shardvault

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestMaintenanceAdmissionCancelsWhileHeld(t *testing.T) {
	for _, operation := range []string{"compact", "split"} {
		t.Run(operation, func(t *testing.T) { testMaintenanceAdmissionCancellation(t, operation) })
	}
}

func testMaintenanceAdmissionCancellation(t *testing.T, operation string) {
	e := openTestEngine(t)
	e.maintenanceAdmission <- struct{}{}
	held := true
	defer func() {
		if held {
			<-e.maintenanceAdmission
		}
	}()
	ctx, cancel := context.WithCancel(t.Context())
	waiting := make(chan struct{})
	observed := &recoveryWaitContext{Context: ctx, waiting: waiting}
	result := make(chan error, 1)
	go func() {
		if operation == "compact" {
			_, err := e.Compact(observed)
			result <- err
			return
		}
		_, err := e.SplitStep(observed)
		result <- err
	}()
	select {
	case <-waiting:
	case err := <-result:
		cancel()
		t.Fatalf("maintenance did not wait: %v", err)
	case <-time.After(time.Second):
		cancel()
		<-e.maintenanceAdmission
		held = false
		<-result
		t.Fatal("maintenance did not wait for admission")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("maintenance cancellation = %v", err)
		}
	case <-time.After(time.Second):
		<-e.maintenanceAdmission
		held = false
		<-result
		t.Fatal("maintenance did not cancel while admission was held")
	}
	testMaintenanceAdmissionRelease(t, e, operation, &held)
}

func testMaintenanceAdmissionRelease(t *testing.T, e *engine, operation string, held *bool) {
	t.Helper()
	waiting := make(chan struct{})
	observed := &recoveryWaitContext{Context: t.Context(), waiting: waiting}
	result := make(chan error, 1)
	go func() {
		if operation == "compact" {
			_, err := e.Compact(observed)
			result <- err
			return
		}
		grew, err := e.SplitStep(observed)
		if err == nil && !grew {
			err = errors.New("split did not grow")
		}
		result <- err
	}()
	select {
	case <-waiting:
	case err := <-result:
		t.Fatalf("uncancelled maintenance did not wait: %v", err)
	case <-time.After(time.Second):
		<-e.maintenanceAdmission
		*held = false
		<-result
		t.Fatal("uncancelled maintenance did not reach admission")
	}
	select {
	case err := <-result:
		t.Fatalf("maintenance entered before release: %v", err)
	default:
	}
	<-e.maintenanceAdmission
	*held = false
	if err := receiveOutcome(t, result); err != nil {
		t.Fatalf("maintenance after release: %v", err)
	}
}

func TestDeferredFsyncWaitsForMaintenanceAdmission(t *testing.T) {
	e := openTestEngine(t)
	e.maintenanceAdmission <- struct{}{}
	done := make(chan struct{})
	go func() {
		e.SetDeferredFsync(true)
		close(done)
	}()
	select {
	case <-done:
		<-e.maintenanceAdmission
		t.Fatal("deferred fsync changed while maintenance admission was held")
	case <-time.After(100 * time.Millisecond):
	}
	if e.DeferredFsyncEnabled() {
		<-e.maintenanceAdmission
		<-done
		t.Fatal("deferred fsync enabled before admission")
	}
	<-e.maintenanceAdmission
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("deferred fsync did not complete after admission")
	}
	if !e.DeferredFsyncEnabled() {
		t.Fatal("deferred fsync did not enable after admission")
	}
}

func TestGrowShardsStopsBeforeSplitWhenCancellationFollowsMeasurement(t *testing.T) {
	saved := shardBytesTarget
	shardBytesTarget = 1
	t.Cleanup(func() { shardBytesTarget = saved })

	shards := openTestEngine(t)
	writeRecords(t, shards, 50)
	initialShards := len(shards.shards)
	probe := &cancellationRaceContext{Context: context.Background(), cancelAt: 1 << 30}
	if _, err := shards.UsedBytes(probe); err != nil {
		t.Fatal(err)
	}
	ctx := &cancellationRaceContext{
		Context:  context.Background(),
		cancelAt: probe.calls.Load() + 1,
	}
	shards.maintenanceAdmission <- struct{}{}
	type outcome struct {
		splits int
		err    error
	}
	result := make(chan outcome, 1)
	done := make(chan struct{})
	t.Cleanup(func() {
		<-shards.maintenanceAdmission
		<-done
	})
	go func() {
		defer close(done)
		splits, err := shards.GrowShards(ctx, 1)
		result <- outcome{splits: splits, err: err}
	}()
	var splits int
	var err error
	select {
	case got := <-result:
		splits, err = got.splits, got.err
	case <-time.After(5 * time.Second):
		t.Fatal("grow waited for maintenance admission after cancellation")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context cancellation", err)
	}
	if splits != 0 || len(shards.shards) != initialShards {
		t.Fatalf(
			"splits = %d and shards = %d, want 0 and %d",
			splits,
			len(shards.shards),
			initialShards,
		)
	}
}

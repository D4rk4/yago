package rwi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type postingWarmupEvent struct {
	operation  string
	view       int
	background bool
	bucket     vault.Name
	key        string
}

type postingWarmupEngine struct {
	vault.Engine
	mutex   sync.Mutex
	events  []postingWarmupEvent
	views   int
	active  int
	maximum int
	entered chan struct{}
	release <-chan struct{}
	failure error
	cancel  context.CancelFunc
	onRead  func(string)
	quota   int64
	used    int64
}

func (e *postingWarmupEngine) record(event postingWarmupEvent) {
	e.mutex.Lock()
	defer e.mutex.Unlock()
	e.events = append(e.events, event)
}

func (e *postingWarmupEngine) snapshot() ([]postingWarmupEvent, int, int) {
	e.mutex.Lock()
	defer e.mutex.Unlock()
	return append([]postingWarmupEvent(nil), e.events...), e.views, e.maximum
}

func (e *postingWarmupEngine) View(ctx context.Context, fn func(vault.EngineTxn) error) error {
	e.mutex.Lock()
	e.views++
	view := e.views
	e.active++
	if e.active > e.maximum {
		e.maximum = e.active
	}
	e.events = append(e.events, postingWarmupEvent{
		operation: "view", view: view, background: vault.IsBackgroundRead(ctx),
	})
	e.mutex.Unlock()
	defer func() {
		e.mutex.Lock()
		e.active--
		e.events = append(e.events, postingWarmupEvent{operation: "end", view: view})
		e.mutex.Unlock()
	}()

	if e.entered != nil {
		select {
		case e.entered <- struct{}{}:
		case <-ctx.Done():
			return fmt.Errorf("context: %w", ctx.Err())
		}
		select {
		case <-e.release:
		case <-ctx.Done():
			return fmt.Errorf("context: %w", ctx.Err())
		}
	}
	if e.cancel != nil {
		e.cancel()
	}
	if vault.IsBackgroundRead(ctx) && e.failure != nil {
		return e.failure
	}
	if err := e.Engine.View(ctx, func(tx vault.EngineTxn) error {
		return fn(postingWarmupTxn{EngineTxn: tx, engine: e, view: view})
	}); err != nil {
		return fmt.Errorf("view: %w", err)
	}
	return nil
}

func (e *postingWarmupEngine) Update(ctx context.Context, fn func(vault.EngineTxn) error) error {
	e.record(postingWarmupEvent{operation: "update"})
	if err := e.Engine.Update(ctx, fn); err != nil {
		return fmt.Errorf("update: %w", err)
	}
	return nil
}

func (e *postingWarmupEngine) QuotaBytes() int64                        { return e.quota }
func (e *postingWarmupEngine) UsedBytes(context.Context) (int64, error) { return e.used, nil }

type postingWarmupTxn struct {
	vault.EngineTxn
	engine *postingWarmupEngine
	view   int
}

func (t postingWarmupTxn) Bucket(name vault.Name) vault.EngineBucket {
	return postingWarmupBucket{
		EngineBucket: t.EngineTxn.Bucket(name),
		engine:       t.engine,
		view:         t.view,
		name:         name,
	}
}

type postingWarmupBucket struct {
	vault.EngineBucket
	engine *postingWarmupEngine
	view   int
	name   vault.Name
}

func (b postingWarmupBucket) record(key vault.Key) {
	b.engine.record(
		postingWarmupEvent{operation: "read", view: b.view, bucket: b.name, key: string(key)},
	)
}

func (b postingWarmupBucket) Get(key vault.Key) []byte {
	b.record(key)
	return b.EngineBucket.Get(key)
}

func (b postingWarmupBucket) Contains(key vault.Key) bool {
	b.record(key)
	if b.engine.onRead != nil {
		b.engine.onRead(string(key))
	}
	if presence, ok := b.EngineBucket.(interface{ Contains(vault.Key) bool }); ok {
		return presence.Contains(key)
	}
	return b.EngineBucket.Get(key) != nil
}

func openPostingWarmup(t *testing.T) (*postingWarmupEngine, PostingIndex, PostingReceiver) {
	t.Helper()
	engine := &postingWarmupEngine{Engine: newScriptedEngine()}
	storage, err := vault.New(engine)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := storage.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	index, intake, _, err := Open(storage, fakeURLDirectory{}, Config{PauseMilliseconds: 5000})
	if err != nil {
		t.Fatal(err)
	}
	return engine, index, intake
}

func warmupPostings(count int) []yagomodel.RWIPosting {
	entries := make([]yagomodel.RWIPosting, count)
	for position := range entries {
		entries[position] = posting("synthetic-word", fmt.Sprintf("synthetic-url-%d", position))
	}
	return entries
}

func warmupPostingKey(entry yagomodel.RWIPosting) string {
	return entry.WordHash.String() + entry.Properties[yagomodel.ColURLHash]
}

func backgroundReadsBeforeUpdate(t *testing.T, events []postingWarmupEvent) map[int][]string {
	t.Helper()
	active := make(map[int]bool)
	reads := make(map[int][]string)
	updated := false
	for _, event := range events {
		switch event.operation {
		case "view":
			if updated || !event.background {
				t.Fatalf("view before update = %t, background = %t", !updated, event.background)
			}
			active[event.view] = true
		case "read":
			if updated || !active[event.view] || event.bucket != PostingsBucket {
				t.Fatalf("unexpected warmup read: %+v, update started = %t", event, updated)
			}
			reads[event.view] = append(reads[event.view], event.key)
		case "end":
			if !active[event.view] || len(reads[event.view]) != 1 {
				t.Fatalf(
					"view %d closed with %d posting reads, want exactly one",
					event.view,
					len(reads[event.view]),
				)
			}
			delete(active, event.view)
		case "update":
			if len(active) != 0 {
				t.Fatalf("posting update started with %d open views", len(active))
			}
			updated = true
		}
	}
	if !updated {
		t.Fatal("posting update did not start")
	}
	return reads
}

func TestPostingPageWarmupReadsBeforeUpdate(t *testing.T) {
	engine, _, intake := openPostingWarmup(t)
	entries := warmupPostings(19)
	if _, err := intake.Receive(t.Context(), entries); err != nil {
		t.Fatal(err)
	}
	events, views, _ := engine.snapshot()
	reads := backgroundReadsBeforeUpdate(t, events)
	if views != len(entries) || len(reads) != len(entries) {
		t.Fatalf(
			"views = %d, views with posting keys = %d, want %d",
			views,
			len(reads),
			len(entries),
		)
	}
	seen := make(map[string]int)
	for _, keys := range reads {
		seen[keys[0]]++
	}
	for _, entry := range entries {
		if seen[warmupPostingKey(entry)] != 1 {
			t.Fatalf(
				"posting key %q read %d times, want once",
				warmupPostingKey(entry),
				seen[warmupPostingKey(entry)],
			)
		}
	}
}

type postingWarmupResult struct {
	receipt Receipt
	err     error
}

func runBlockedWarmup(t *testing.T, entries int, expectedReaders int) (*postingWarmupEngine, int) {
	t.Helper()
	engine, _, intake := openPostingWarmup(t)
	engine.entered = make(chan struct{}, entries+16)
	release := make(chan struct{})
	engine.release = release
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	result := make(chan postingWarmupResult, 1)
	go func() {
		receipt, err := intake.Receive(ctx, warmupPostings(entries))
		result <- postingWarmupResult{receipt: receipt, err: err}
	}()
	for range expectedReaders {
		select {
		case <-engine.entered:
		case outcome := <-result:
			t.Fatalf("intake returned before %d concurrent views: %+v", expectedReaders, outcome)
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %d concurrent views", expectedReaders)
		}
	}
	unblock()
	select {
	case outcome := <-result:
		if outcome.err != nil || outcome.receipt.Busy {
			t.Fatalf("intake = %+v, %v", outcome.receipt, outcome.err)
		}
	case <-ctx.Done():
		t.Fatal("intake did not finish after releasing views")
	}
	_, _, maximum := engine.snapshot()
	return engine, maximum
}

func TestPostingPageWarmupReadersOverlap(t *testing.T) {
	_, maximum := runBlockedWarmup(t, 2, 2)
	if maximum < 2 {
		t.Fatalf("concurrent views = %d, want at least 2", maximum)
	}
}

func warmupReadGate(
	entered chan<- string,
	releaseAll <-chan struct{},
	gates map[string]<-chan struct{},
) func(string) {
	return func(key string) {
		entered <- key
		select {
		case <-gates[key]:
		case <-releaseAll:
		}
	}
}

func nextWarmupRead(t *testing.T, ctx context.Context, entered <-chan string) string {
	t.Helper()
	select {
	case key := <-entered:
		return key
	case <-ctx.Done():
		t.Fatal("timed out waiting for a strided posting read")
		return ""
	}
}

func TestPostingPageWarmupUsesStridedWorkers(t *testing.T) {
	engine, _, intake := openPostingWarmup(t)
	entries := warmupPostings(19)
	entered := make(chan string, len(entries))
	releaseAll := make(chan struct{})
	releaseFirst := make(chan struct{})
	releaseSecond := make(chan struct{})
	first := warmupPostingKey(entries[0])
	second := warmupPostingKey(entries[8])
	engine.onRead = warmupReadGate(entered, releaseAll, map[string]<-chan struct{}{
		first: releaseFirst, second: releaseSecond,
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	done := make(chan postingWarmupResult, 1)
	go func() {
		receipt, err := intake.Receive(ctx, entries)
		done <- postingWarmupResult{receipt: receipt, err: err}
	}()
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(releaseAll) }) }
	t.Cleanup(func() {
		cancel()
		unblock()
	})
	firstReads := make(map[string]bool)
	for range 8 {
		firstReads[nextWarmupRead(t, ctx, entered)] = true
	}
	for _, entry := range entries[:8] {
		if !firstReads[warmupPostingKey(entry)] {
			t.Fatalf("first reads = %v, missing %q", firstReads, warmupPostingKey(entry))
		}
	}
	close(releaseFirst)
	if key := nextWarmupRead(t, ctx, entered); key != second {
		t.Fatalf("second read = %q, want %q", key, second)
	}
	close(releaseSecond)
	if key := nextWarmupRead(t, ctx, entered); key != warmupPostingKey(entries[16]) {
		t.Fatalf("third read = %q, want %q", key, warmupPostingKey(entries[16]))
	}
	unblock()
	select {
	case outcome := <-done:
		if outcome.err != nil || outcome.receipt.Busy {
			t.Fatalf("intake = %+v, %v", outcome.receipt, outcome.err)
		}
	case <-ctx.Done():
		t.Fatal("intake did not finish after releasing the workers")
	}
}

func TestPostingPageWarmupReaderBound(t *testing.T) {
	for _, test := range []struct{ entries, readers int }{{80, 8}, {3, 3}} {
		t.Run(fmt.Sprint(test.entries), func(t *testing.T) {
			engine, maximum := runBlockedWarmup(t, test.entries, test.readers)
			_, views, _ := engine.snapshot()
			if views != test.entries || maximum != test.readers {
				t.Fatalf(
					"views = %d, concurrent maximum = %d, want %d views and %d concurrent",
					views,
					maximum,
					test.entries,
					test.readers,
				)
			}
		})
	}
}

func TestPostingPageWarmupSkipsEmptyAndCapacity(t *testing.T) {
	engine, _, intake := openPostingWarmup(t)
	receipt, err := intake.Receive(t.Context(), nil)
	if err != nil || !reflect.DeepEqual(receipt, Receipt{}) {
		t.Fatalf("empty intake = %+v, %v", receipt, err)
	}
	if events, _, _ := engine.snapshot(); len(events) != 0 {
		t.Fatalf("empty intake accessed engine: %v", events)
	}
	engine.quota, engine.used = 1, 1
	receipt, err = intake.Receive(t.Context(), warmupPostings(1))
	if err != nil || !receipt.Busy || receipt.Pause != 5000 {
		t.Fatalf("capacity intake = %+v, %v", receipt, err)
	}
	if events, _, _ := engine.snapshot(); len(events) != 0 {
		t.Fatalf("capacity intake accessed posting views or updates: %v", events)
	}
	control, _, available := openPostingWarmup(t)
	if _, err := available.Receive(t.Context(), warmupPostings(1)); err != nil {
		t.Fatal(err)
	}
	if events, _, _ := control.snapshot(); len(backgroundReadsBeforeUpdate(t, events)) != 1 {
		t.Fatal("available intake did not warm the posting")
	}
}

func captureWarmupLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &output
}

func readWarmupPostings(t *testing.T, index PostingIndex) []yagomodel.RWIPosting {
	t.Helper()
	var stored []yagomodel.RWIPosting
	err := index.ScanWord(
		t.Context(),
		yagomodel.WordHash("synthetic-word"),
		func(entry yagomodel.RWIPosting) (bool, error) {
			stored = append(stored, entry)
			return true, nil
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	return stored
}

func TestPostingPageWarmupFailureKeepsReceipt(t *testing.T) {
	output := captureWarmupLog(t)
	entries := warmupPostings(19)
	_, baselineIndex, baselineIntake := openPostingWarmup(t)
	baseline, err := baselineIntake.Receive(t.Context(), entries)
	if err != nil {
		t.Fatal(err)
	}
	baselinePostings := readWarmupPostings(t, baselineIndex)
	engine, index, intake := openPostingWarmup(t)
	engine.failure = errors.New("synthetic view failure")
	receipt, err := intake.Receive(t.Context(), entries)
	if err != nil || !reflect.DeepEqual(receipt, baseline) {
		t.Fatalf("failed warmup intake = %+v, %v; want %+v", receipt, err, baseline)
	}
	if got := readWarmupPostings(t, index); !reflect.DeepEqual(got, baselinePostings) {
		t.Fatalf("stored postings = %v, want %v", got, baselinePostings)
	}
	log := output.String()
	if strings.Count(log, "level=WARN") != 8 ||
		strings.Count(log, "msg=\"rwi posting page warmup failed\"") != 8 ||
		strings.Count(log, "synthetic view failure") != 8 ||
		strings.Count(log, "error=") != 8 {
		t.Fatalf("warmup warnings = %q, want one warning and error per failed reader", log)
	}
}

func TestPostingPageWarmupCancellationDoesNotWarn(t *testing.T) {
	for _, failure := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(failure.Error(), func(t *testing.T) {
			output := captureWarmupLog(t)
			engine, _, intake := openPostingWarmup(t)
			engine.failure = fmt.Errorf("synthetic view: %w", failure)
			receipt, err := intake.Receive(t.Context(), warmupPostings(1))
			if err != nil || receipt.Busy {
				t.Fatalf("intake = %+v, %v", receipt, err)
			}
			_, views, _ := engine.snapshot()
			if views != 1 || output.Len() != 0 {
				t.Fatalf(
					"views = %d, warnings = %q, want one view and no warning",
					views,
					output.String(),
				)
			}
		})
	}
	t.Run("cancel context in view", func(t *testing.T) {
		output := captureWarmupLog(t)
		engine, _, intake := openPostingWarmup(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		engine.cancel = cancel
		receipt, err := intake.Receive(ctx, warmupPostings(1))
		if err != nil || !receipt.Busy || receipt.Pause != 5000 || output.Len() != 0 {
			t.Fatalf("canceled intake = %+v, %v, warnings %q", receipt, err, output.String())
		}
	})
}

func TestPostingPageWarmupStopsAfterCancellation(t *testing.T) {
	output := captureWarmupLog(t)
	engine, _, intake := openPostingWarmup(t)
	entered := make(chan string, 16)
	release := make(chan struct{})
	engine.onRead = func(key string) {
		entered <- key
		<-release
	}
	ctx, cancel := context.WithCancel(t.Context())
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	done := make(chan postingWarmupResult, 1)
	go func() {
		receipt, err := intake.Receive(ctx, warmupPostings(16))
		done <- postingWarmupResult{receipt: receipt, err: err}
	}()
	t.Cleanup(func() {
		cancel()
		unblock()
	})
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	for range 8 {
		select {
		case <-entered:
		case <-timeout.C:
			t.Fatal("eight posting reads did not start")
		}
	}
	cancel()
	unblock()
	select {
	case outcome := <-done:
		if outcome.err != nil || !outcome.receipt.Busy || outcome.receipt.Pause != 5000 {
			t.Fatalf("canceled intake = %+v, %v", outcome.receipt, outcome.err)
		}
	case <-timeout.C:
		t.Fatal("canceled intake did not finish")
	}
	events, _, _ := engine.snapshot()
	read := 0
	for _, event := range events {
		if event.operation == "read" {
			read++
		}
	}
	if read != 8 || output.Len() != 0 {
		t.Fatalf(
			"posting reads = %d, warnings = %q; want eight reads and no warning",
			read,
			output.String(),
		)
	}
}

func TestPostingPageWarmupInvalidURLHash(t *testing.T) {
	invalid := yagomodel.RWIPosting{
		WordHash:   yagomodel.WordHash("invalid"),
		Properties: map[string]string{},
	}
	_, _, baseline := openPostingWarmup(t)
	_, baselineErr := baseline.Receive(t.Context(), []yagomodel.RWIPosting{invalid})
	if !errors.Is(baselineErr, yagomodel.ErrInvalidHash) {
		t.Fatalf("baseline error = %v, want invalid hash", baselineErr)
	}
	engine, _, intake := openPostingWarmup(t)
	entries := warmupPostings(10)
	entries[0] = invalid
	_, err := intake.Receive(t.Context(), entries)
	if err == nil || err.Error() != baselineErr.Error() {
		t.Fatalf("invalid intake error = %v, want %v", err, baselineErr)
	}
	events, _, _ := engine.snapshot()
	reads := backgroundReadsBeforeUpdate(t, events)
	seen := make(map[string]bool)
	for _, keys := range reads {
		for _, key := range keys {
			seen[key] = true
		}
	}
	for _, entry := range entries[1:] {
		if !seen[warmupPostingKey(entry)] {
			t.Fatalf("valid posting key %q was not warmed", warmupPostingKey(entry))
		}
	}
	if len(seen) != len(entries)-1 {
		t.Fatalf("valid warmed keys = %v, want %d keys", seen, len(entries)-1)
	}
}

func TestPostingPageWarmupPreservesPostings(t *testing.T) {
	engine, index, intake := openPostingWarmup(t)
	entries := warmupPostings(3)
	if _, err := intake.Receive(t.Context(), entries); err != nil {
		t.Fatal(err)
	}
	events, _, _ := engine.snapshot()
	if len(backgroundReadsBeforeUpdate(t, events)) != len(entries) {
		t.Fatal("stored postings were not warmed")
	}
	stored := readWarmupPostings(t, index)
	byURL := make(map[string]yagomodel.RWIPosting)
	for _, entry := range stored {
		byURL[entry.Properties[yagomodel.ColURLHash]] = entry
	}
	if len(byURL) != len(entries) {
		t.Fatalf("stored %d postings, want %d", len(byURL), len(entries))
	}
	for _, entry := range entries {
		if got := byURL[entry.Properties[yagomodel.ColURLHash]]; !reflect.DeepEqual(got, entry) {
			t.Fatalf("stored posting = %+v, want %+v", got, entry)
		}
	}
}

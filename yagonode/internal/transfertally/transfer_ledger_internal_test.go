package transfertally

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const promptTotalsLimit = 500 * time.Millisecond

type heldTallyEngine struct {
	*tallyStubEngine
	writeStarted chan struct{}
	writeAllowed chan struct{}
	allowAll     func()
}

func newHeldTallyEngine(t *testing.T) *heldTallyEngine {
	t.Helper()
	engine := &heldTallyEngine{
		tallyStubEngine: newTallyStubEngine(),
		writeStarted:    make(chan struct{}, 8),
		writeAllowed:    make(chan struct{}),
	}
	engine.allowAll = sync.OnceFunc(func() { close(engine.writeAllowed) })
	t.Cleanup(engine.allowAll)

	return engine
}

func (e *heldTallyEngine) Update(ctx context.Context, fn func(vault.EngineTxn) error) error {
	e.writeStarted <- struct{}{}
	<-e.writeAllowed

	return e.tallyStubEngine.Update(ctx, fn)
}

func addTransfers(t *testing.T, tally *Tally, amounts Totals) {
	t.Helper()
	for _, transfer := range []struct {
		add    func(context.Context, int) error
		amount int64
	}{
		{tally.AddSentWords, amounts.SentWords},
		{tally.AddReceivedWords, amounts.ReceivedWords},
		{tally.AddSentURLs, amounts.SentURLs},
		{tally.AddReceivedURLs, amounts.ReceivedURLs},
	} {
		if err := transfer.add(t.Context(), int(transfer.amount)); err != nil {
			t.Fatalf("add transfer: %v", err)
		}
	}
}

func startHeldFlush(t *testing.T, tally *Tally) <-chan error {
	t.Helper()
	flushed := make(chan error, 1)
	go func() { flushed <- tally.Flush(context.Background()) }()

	return flushed
}

func assertPromptTotals(t *testing.T, tally *Tally, want Totals) {
	t.Helper()
	type answer struct {
		totals Totals
		err    error
	}
	answered := make(chan answer, 1)
	go func() {
		totals, err := tally.Totals(context.Background())
		answered <- answer{totals, err}
	}()
	select {
	case got := <-answered:
		if got.err != nil {
			t.Fatalf("Totals: %v", got.err)
		}
		assertTransferTallyTotals(t, got.totals, want)
	case <-time.After(promptTotalsLimit):
		t.Fatalf("totals did not answer in %v while a flush waited for storage", promptTotalsLimit)
	}
}

func TestTallyTotalsDoNotWaitForRunningFlush(t *testing.T) {
	engine := newHeldTallyEngine(t)
	tally := openStubTally(t, engine)
	want := Totals{SentWords: 2, ReceivedWords: 3, SentURLs: 5, ReceivedURLs: 7}
	addTransfers(t, tally, want)

	flushed := startHeldFlush(t, tally)
	for range 4 {
		<-engine.writeStarted
		assertPromptTotals(t, tally, want)
		engine.writeAllowed <- struct{}{}
	}
	if err := <-flushed; err != nil {
		t.Fatalf("Flush: %v", err)
	}

	assertPromptTotals(t, tally, want)
	assertPromptTotals(t, openStubTally(t, engine.tallyStubEngine), want)
}

func TestTallyKeepsTotalsWhenWriteOfFlushFails(t *testing.T) {
	for name, scenario := range map[string]struct {
		refusedWrite int
		stored       Totals
	}{
		"first write": {refusedWrite: 1},
		"later write": {refusedWrite: 2, stored: Totals{SentWords: 2}},
	} {
		t.Run(name, func(t *testing.T) {
			assertTallyKeepsTotalsAcrossRefusedWrite(t, scenario.refusedWrite, scenario.stored)
		})
	}
}

func assertTallyKeepsTotalsAcrossRefusedWrite(t *testing.T, refusedWrite int, stored Totals) {
	t.Helper()
	engine := newHeldTallyEngine(t)
	engine.failUpdateCall = refusedWrite
	engine.updateError = errors.New("write refused")
	tally := openStubTally(t, engine)
	addTransfers(t, tally, Totals{SentWords: 2, ReceivedWords: 3, SentURLs: 5, ReceivedURLs: 7})

	flushed := startHeldFlush(t, tally)
	for range refusedWrite - 1 {
		<-engine.writeStarted
		engine.writeAllowed <- struct{}{}
	}
	<-engine.writeStarted
	addTransfers(t, tally, Totals{SentWords: 11, ReceivedWords: 13, SentURLs: 17, ReceivedURLs: 19})
	want := Totals{SentWords: 13, ReceivedWords: 16, SentURLs: 22, ReceivedURLs: 26}
	assertPromptTotals(t, tally, want)
	engine.writeAllowed <- struct{}{}
	if err := <-flushed; !errors.Is(err, engine.updateError) {
		t.Fatalf("Flush error = %v, want %v", err, engine.updateError)
	}

	assertPromptTotals(t, tally, want)
	assertPromptTotals(t, openStubTally(t, engine.tallyStubEngine), stored)
	engine.allowAll()
	if err := tally.Flush(t.Context()); err != nil {
		t.Fatalf("retry Flush: %v", err)
	}
	assertPromptTotals(t, tally, want)
	assertPromptTotals(t, openStubTally(t, engine.tallyStubEngine), want)
}

func TestTallyRunsOneFlushAtATime(t *testing.T) {
	engine := newHeldTallyEngine(t)
	tally := openStubTally(t, engine)
	addTransfers(t, tally, Totals{SentWords: 2})
	first := startHeldFlush(t, tally)
	<-engine.writeStarted
	addTransfers(t, tally, Totals{SentWords: 3})

	second := startHeldFlush(t, tally)
	select {
	case <-engine.writeStarted:
		t.Fatal("second flush wrote while the first flush waited for storage")
	case <-time.After(promptTotalsLimit):
	}
	want := Totals{SentWords: 5}
	assertPromptTotals(t, tally, want)

	engine.allowAll()
	for _, flushed := range []<-chan error{first, second} {
		if err := <-flushed; err != nil {
			t.Fatalf("Flush: %v", err)
		}
	}
	assertPromptTotals(t, tally, want)
	assertPromptTotals(t, openStubTally(t, engine.tallyStubEngine), want)
}

func TestTallyReportsStoredTotalsUnchanged(t *testing.T) {
	engine := newTallyStubEngine()
	engine.buckets[tallyBucket] = map[string][]byte{
		string(sentWordsKey):     []byte("23"),
		string(receivedWordsKey): []byte("29"),
		string(sentURLsKey):      []byte("31"),
		string(receivedURLsKey):  []byte("37"),
	}
	tally := openStubTally(t, engine)
	want := Totals{SentWords: 23, ReceivedWords: 29, SentURLs: 31, ReceivedURLs: 37}

	assertPromptTotals(t, tally, want)
	if err := tally.Flush(t.Context()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if engine.updateCalls != 0 {
		t.Fatalf("writes without a transfer = %d, want none", engine.updateCalls)
	}
	assertPromptTotals(t, openStubTally(t, engine), want)
}

func TestTallyOpenDefersCorruptStoredTotal(t *testing.T) {
	engine := newTallyStubEngine()
	engine.buckets[tallyBucket] = map[string][]byte{string(receivedWordsKey): []byte("many")}
	storage, err := vault.New(engine)
	if err != nil {
		t.Fatalf("vault.New: %v", err)
	}

	tally, err := Open(t.Context(), storage)
	if err != nil {
		t.Fatalf("Open error = %v, want nil (load error is deferred to Totals)", err)
	}
	if _, err := tally.Totals(t.Context()); !errors.Is(err, ErrBadTransferTally) {
		t.Fatalf("Totals error = %v, want %v", err, ErrBadTransferTally)
	}
}

func TestTallyOpenDefersLoadError(t *testing.T) {
	storage, err := vault.New(newTallyStubEngine())
	if err != nil {
		t.Fatalf("vault.New: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	tally, err := Open(ctx, storage)
	if err != nil {
		t.Fatalf("Open error = %v, want nil (load error is deferred)", err)
	}
	if _, err := tally.Totals(t.Context()); !errors.Is(err, context.Canceled) {
		t.Fatalf("Totals error = %v, want %v", err, context.Canceled)
	}
}

func TestTallyTotalsRefuseCanceledContext(t *testing.T) {
	tally := openStubTally(t, newTallyStubEngine())
	addTransfers(t, tally, Totals{SentWords: 2})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	totals, err := tally.Totals(ctx)
	if !errors.Is(err, context.Canceled) || totals != (Totals{}) {
		t.Fatalf("Totals = %+v, %v, want %v", totals, err, context.Canceled)
	}
}

func TestTallyDefersLoadErrorForNegativeStoredTotal(t *testing.T) {
	engine := newTallyStubEngine()
	engine.buckets[tallyBucket] = map[string][]byte{string(sentWordsKey): []byte("-1")}
	storage, err := vault.New(engine)
	if err != nil {
		t.Fatalf("vault.New: %v", err)
	}

	tally, err := Open(t.Context(), storage)
	if err != nil {
		t.Fatalf("Open error = %v, want nil (load error is deferred)", err)
	}
	if _, err := tally.Totals(t.Context()); !errors.Is(err, ErrBadTransferTally) {
		t.Fatalf("Totals error = %v, want %v", err, ErrBadTransferTally)
	}
}

func TestTallyAdmitsZeroStoredTotal(t *testing.T) {
	engine := newTallyStubEngine()
	engine.buckets[tallyBucket] = map[string][]byte{string(sentWordsKey): []byte("0")}
	storage, err := vault.New(engine)
	if err != nil {
		t.Fatalf("vault.New: %v", err)
	}

	tally, err := Open(t.Context(), storage)
	if err != nil {
		t.Fatalf("Open error = %v, want nil", err)
	}
	totals, err := tally.Totals(t.Context())
	if err != nil {
		t.Fatalf("Totals error = %v, want nil", err)
	}
	if totals.SentWords != 0 {
		t.Fatalf("SentWords = %d, want 0", totals.SentWords)
	}
}

package yagonode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/crawlresults"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/recrawlfrontier"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type failFirstScheduleRecorder struct {
	observedRecrawlFetchRecorder
	fail bool
}

func (r *failFirstScheduleRecorder) RecordObservedFetches(
	ctx context.Context,
	fetches []crawlresults.ObservedFetch,
	unchanged bool,
) error {
	if r.fail {
		r.fail = false
		return errors.New("synthetic schedule write failure")
	}
	return r.observedRecrawlFetchRecorder.RecordObservedFetches(ctx, fetches, unchanged)
}

type completionRejectingEngine struct {
	*ctrlEngine
	rejectWrites bool
	writes       int
}

func (e *completionRejectingEngine) Update(
	ctx context.Context,
	apply func(vault.EngineTxn) error,
) error {
	return e.ctrlEngine.Update(ctx, func(tx vault.EngineTxn) error {
		return apply(completionRejectingTxn{EngineTxn: tx, engine: e})
	})
}

func (e *completionRejectingEngine) View(
	ctx context.Context,
	read func(vault.EngineTxn) error,
) error {
	return e.ctrlEngine.View(ctx, func(tx vault.EngineTxn) error {
		return read(completionRejectingTxn{EngineTxn: tx})
	})
}

type completionRejectingTxn struct {
	vault.EngineTxn
	engine *completionRejectingEngine
}

func (t completionRejectingTxn) Bucket(name vault.Name) vault.EngineBucket {
	bucket := t.EngineTxn.Bucket(name)
	if name == "crawl_url_observations" && t.engine != nil {
		return completionRejectingBucket{EngineBucket: bucket, engine: t.engine}
	}
	return orderedTestBucket{EngineBucket: bucket}
}

type completionRejectingBucket struct {
	vault.EngineBucket
	engine *completionRejectingEngine
}

func (b completionRejectingBucket) Put(key vault.Key, value []byte) error {
	b.engine.writes++
	if b.engine.rejectWrites {
		return errors.New("synthetic observation completion failure")
	}
	if err := b.EngineBucket.Put(key, value); err != nil {
		return fmt.Errorf("write observation: %w", err)
	}
	return nil
}

type failFirstDocumentRead struct {
	documentstore.DocumentDirectory
	fail bool
}

func (d *failFirstDocumentRead) Document(
	ctx context.Context,
	url string,
) (documentstore.Document, bool, error) {
	if d.fail {
		d.fail = false
		return documentstore.Document{}, false, errStoredDocumentUnreadable
	}
	document, found, err := d.DocumentDirectory.Document(ctx, url)
	if err != nil {
		return documentstore.Document{}, false, fmt.Errorf("read document: %w", err)
	}

	return document, found, nil
}

type recrawlRetryRun struct {
	engine    *completionRejectingEngine
	storage   *vault.Vault
	frontier  *recrawlfrontier.Frontier
	directory documentstore.DocumentDirectory
	stream    *redirectTestStream
	consumer  *crawlresults.IngestConsumer
	profile   yagocrawlcontract.CrawlProfile
	revision  yagocrawlcontract.DocumentRevision
}

func openRecrawlRetryRun(t *testing.T) *recrawlRetryRun {
	t.Helper()
	run := &recrawlRetryRun{
		engine:  &completionRejectingEngine{ctrlEngine: newCtrlEngine()},
		stream:  &redirectTestStream{out: make(chan crawlresults.IngestDelivery, 2)},
		profile: yagocrawlcontract.CrawlProfile{Handle: "profile", RecrawlIfOlder: time.Hour},
	}
	run.open(t)
	if err := run.frontier.RecordProfile(
		t.Context(),
		run.profile,
		yagocrawlcontract.CrawlOrderPriorityNormal,
	); err != nil {
		t.Fatal(err)
	}
	run.revision = seedGroupedConditionalSource(
		t,
		run.stream,
		run.consumer,
		run.frontier,
		run.profile,
	)
	return run
}

func (run *recrawlRetryRun) open(t *testing.T) {
	t.Helper()
	storage, err := vault.New(run.engine)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	frontier, err := recrawlfrontier.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	directory, documents, err := documentstore.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	history, err := crawlresults.OpenURLObservationHistory(storage)
	if err != nil {
		t.Fatal(err)
	}
	consumer := crawlresults.NewIngestConsumer(
		run.stream,
		documents,
		documentLineageTestURLReceiver{},
		documentLineageTestPostingReceiver{},
	)
	conditional := conditionalRecrawl{frontier: frontier, documents: directory}
	consumer.RecordFetches(newValidatedRecrawlFetchRecorder(conditional))
	consumer.RecordConditionalRecrawl(conditional)
	consumer.OrderObservations(history)
	run.storage, run.frontier, run.directory, run.consumer = storage, frontier, directory, consumer
}

func (run *recrawlRetryRun) reopen(t *testing.T) {
	t.Helper()
	run.engine.rejectWrites = false
	if err := run.storage.Close(); err != nil {
		t.Fatal(err)
	}
	run.open(t)
}

func (run *recrawlRetryRun) unchangedDelivery(settled chan string) crawlresults.IngestDelivery {
	page := runtimeRedirectBatch(
		"https://example.test/requested",
		"first",
		conditionalBase.Add(time.Hour),
	)
	page.ObservationID = "new-full"
	page.ProfileHandle = run.profile.Handle
	page.ResponseValidators = &yagocrawlcontract.HTTPValidators{ETag: `"new"`}
	delivery := redirectSettlingDelivery(page, settled)
	delivery.CrawlProfile = &run.profile
	return delivery
}

func assertRetryDeadline(t *testing.T, frontier *recrawlfrontier.Frontier, deadline time.Time) {
	t.Helper()
	for _, check := range []struct {
		at   time.Time
		want int
	}{{deadline.Add(-time.Nanosecond), 0}, {deadline, 1}} {
		due, err := frontier.ClaimDue(t.Context(), check.at, 1)
		if err != nil || len(due) != check.want {
			t.Fatalf("due at %v = %+v, error = %v, want %d", check.at, due, err, check.want)
		}
	}
}

func TestRecordedNotModifiedHistoryRedeliveryAfterReopen(t *testing.T) {
	for _, grouped := range []bool{false, true} {
		t.Run(map[bool]string{false: "single", true: "grouped"}[grouped], func(t *testing.T) {
			verifyNotModifiedHistoryRedelivery(t, grouped)
		})
	}
}

func verifyNotModifiedHistoryRedelivery(t *testing.T, grouped bool) {
	t.Helper()
	run := openRecrawlRetryRun(t)
	settled := make(chan string, 2)
	page := groupedNotModifiedDelivery(run.revision, run.profile.Handle, settled)
	page.Batch.ObservedAt = conditionalBase.Add(2 * time.Hour)
	page.Batch.ResponseValidators = &yagocrawlcontract.HTTPValidators{ETag: `"newer"`}
	page.CrawlProfile = &run.profile
	run.engine.rejectWrites = true
	run.stream.out <- page
	assertFailedNotModifiedSettlement(t, run, settled, grouped)
	assertNotModifiedRetryBinding(t, run.frontier, page.Batch)
	run.reopen(t)
	run.stream.out <- page
	assertConditionalRetrySettlement(t, run.consumer, settled, "recorded")
	older := runtimeRedirectBatch(
		page.Batch.SourceURL,
		"older",
		page.Batch.ObservedAt.Add(-time.Second),
	)
	older.ProfileHandle = run.profile.Handle
	older.ResponseValidators = &yagocrawlcontract.HTTPValidators{ETag: `"older"`}
	run.stream.out <- redirectSettlingDelivery(older, settled)
	assertConditionalRetrySettlement(t, run.consumer, settled, "ack")
	stored, found, err := run.directory.Document(t.Context(), page.Batch.SourceURL)
	if err != nil || !found || stored.ContentHash != run.revision.ContentHash ||
		!stored.FetchedAt.Equal(run.revision.FetchedAt) {
		t.Fatalf("document after retry = %+v, present = %t, error = %v", stored, found, err)
	}
	assertNotModifiedRetryBinding(t, run.frontier, page.Batch)
	assertRetryDeadline(t, run.frontier, page.Batch.ObservedAt.Add(90*time.Minute))
}

func assertFailedNotModifiedSettlement(
	t *testing.T,
	run *recrawlRetryRun,
	settled chan string,
	grouped bool,
) {
	t.Helper()
	if !grouped {
		assertConditionalRetrySettlement(t, run.consumer, settled, "nak")
		return
	}
	other := yagocrawlcontract.IngestBatch{
		SourceURL:   "https://example.test/other",
		NotModified: &yagocrawlcontract.NotModifiedObservation{},
	}
	run.stream.out <- redirectSettlingDelivery(other, settled)
	stop := runRedirectConsumer(t, run.consumer)
	outcomes := map[string]int{}
	for range 2 {
		outcomes[awaitRedirectSettlement(t, settled)]++
	}
	stop()
	if outcomes["nak"] != 1 || outcomes["ack"] != 1 {
		t.Fatalf("group settlements = %v", outcomes)
	}
}

func assertNotModifiedRetryBinding(
	t *testing.T,
	frontier *recrawlfrontier.Frontier,
	page yagocrawlcontract.IngestBatch,
) {
	t.Helper()
	binding, found, err := frontier.ValidatorBinding(t.Context(), page.SourceURL)
	if err != nil || !found || !binding.ObservedAt.Equal(page.ObservedAt) ||
		binding.Validators.ETag != `"newer"` {
		t.Fatalf("binding = %+v, present = %t, error = %v", binding, found, err)
	}
}

type retryScheduleState struct {
	ObservedAt    time.Time
	ObservationID string
	NextDueAt     time.Time
}

func retrySchedule(t *testing.T, run *recrawlRetryRun, url string) retryScheduleState {
	t.Helper()
	hash, err := yagomodel.HashURL(url)
	if err != nil {
		t.Fatal(err)
	}
	var state retryScheduleState
	err = run.storage.View(t.Context(), func(tx *vault.Txn) error {
		raw, found := tx.ReadBucketValue("recrawl_records", vault.Key(string(hash)))
		if !found {
			return errors.New("schedule missing")
		}
		return json.Unmarshal(raw, &state)
	})
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func assertRetryBindingAbsent(t *testing.T, run *recrawlRetryRun, url string) {
	t.Helper()
	binding, found, err := run.frontier.ValidatorBinding(t.Context(), url)
	if err != nil || found {
		t.Fatalf("binding = %+v, present = %t, error = %v", binding, found, err)
	}
}

func TestFailedScheduleWriteDefersValidatorBindingUntilRetry(t *testing.T) {
	run := openRecrawlRetryRun(t)
	settled := make(chan string, 1)
	delivery := run.unchangedDelivery(settled)
	recorder := &failFirstScheduleRecorder{
		observedRecrawlFetchRecorder: observedRecrawlFetchRecorder{run.frontier},
		fail:                         true,
	}
	run.consumer.RecordFetches(recorder)
	before := retrySchedule(t, run, delivery.Batch.SourceURL)
	run.engine.rejectWrites = true
	run.stream.out <- delivery
	assertConditionalRetrySettlement(t, run.consumer, settled, "nak")
	assertRetryBindingAbsent(t, run, delivery.Batch.SourceURL)
	if after := retrySchedule(t, run, delivery.Batch.SourceURL); after != before {
		t.Fatalf("schedule after failed write = %+v, want %+v", after, before)
	}
	run.reopen(t)
	run.stream.out <- delivery
	assertConditionalRetrySettlement(t, run.consumer, settled, "ack")
	binding, found, err := run.frontier.ValidatorBinding(t.Context(), delivery.Batch.SourceURL)
	if err != nil || !found || !binding.Revision.Matches(run.revision) ||
		!binding.ObservedAt.Equal(delivery.Batch.ObservedAt) {
		t.Fatalf("binding = %+v, present = %t, error = %v", binding, found, err)
	}
	assertRetryDeadline(t, run.frontier, delivery.Batch.Document.FetchedAt.Add(90*time.Minute))
}

func TestFailedScheduleWriteDispatchesUnconditionalRecrawl(t *testing.T) {
	run := openRecrawlRetryRun(t)
	settled := make(chan string, 1)
	delivery := run.unchangedDelivery(settled)
	before := retrySchedule(t, run, delivery.Batch.SourceURL)
	run.consumer.RecordFetches(&failFirstScheduleRecorder{
		observedRecrawlFetchRecorder: observedRecrawlFetchRecorder{run.frontier}, fail: true,
	})
	run.stream.out <- delivery
	assertConditionalRetrySettlement(t, run.consumer, settled, "ack")
	assertRetryBindingAbsent(t, run, delivery.Batch.SourceURL)
	if after := retrySchedule(t, run, delivery.Batch.SourceURL); after != before {
		t.Fatalf("schedule after failed write = %+v, want %+v", after, before)
	}
	run.stream.out <- delivery
	assertConditionalRetrySettlement(t, run.consumer, settled, "ack")
	assertRetryBindingAbsent(t, run, delivery.Batch.SourceURL)
	publisher := &capturingPublisher{}
	recrawlSweeper{
		frontier: run.frontier, publisher: publisher, backlog: publisher,
		mint: func() []byte { return []byte("recrawl") },
		now:  func() time.Time { return before.NextDueAt }, batch: 1,
		conditional: conditionalRecrawl{frontier: run.frontier, documents: run.directory},
	}.sweepOnce(t.Context())
	orders := publisher.snapshot()
	if len(orders) != 1 || len(orders[0].Requests) != 1 ||
		orders[0].Requests[0].URL != delivery.Batch.SourceURL ||
		orders[0].Requests[0].ConditionalFetch != nil {
		t.Fatalf("recrawl orders = %+v, want one unconditional request", orders)
	}
}

func TestRedirectScheduleFailureClearsValidatorsBeforeOlderNotModified(t *testing.T) {
	run := openRecrawlRetryRun(t)
	settled := make(chan string, 1)
	const source = "https://example.test/requested"
	before := retrySchedule(t, run, source)
	redirect := runtimeRedirectBatch(
		"https://example.test/fetched",
		"redirect",
		conditionalBase.Add(2*time.Hour),
	)
	redirect.RedirectSourceURL = source
	redirect.ProfileHandle = run.profile.Handle
	redirect.ResponseValidators = firstValidators()
	delivery := redirectSettlingDelivery(redirect, settled)
	delivery.CrawlProfile = &run.profile
	run.consumer.RecordFetches(&failFirstScheduleRecorder{
		observedRecrawlFetchRecorder: observedRecrawlFetchRecorder{run.frontier}, fail: true,
	})
	run.stream.out <- delivery
	assertConditionalRetrySettlement(t, run.consumer, settled, "ack")
	assertRetryBindingAbsent(t, run, source)
	if after := retrySchedule(t, run, source); after != before {
		t.Fatalf("schedule after failed redirect = %+v, want %+v", after, before)
	}
	run.stream.out <- delivery
	assertConditionalRetrySettlement(t, run.consumer, settled, "ack")
	assertRetryBindingAbsent(t, run, source)
	page := groupedNotModifiedDelivery(run.revision, run.profile.Handle, settled)
	page.Batch.ObservedAt = conditionalBase.Add(time.Hour)
	page.CrawlProfile = &run.profile
	run.stream.out <- page
	assertConditionalRetrySettlement(t, run.consumer, settled, "ack")
	assertRetryBindingAbsent(t, run, source)
	assertRetryDeadline(t, run.frontier, before.NextDueAt)
}

func TestOlderFailedScheduleKeepsNewerValidators(t *testing.T) {
	run := openRecrawlRetryRun(t)
	settled := make(chan string, 1)
	const source = "https://example.test/requested"
	binding, found, err := run.frontier.ValidatorBinding(t.Context(), source)
	if err != nil || !found {
		t.Fatalf("initial binding = %+v, present = %t, error = %v", binding, found, err)
	}
	binding.ObservedAt = conditionalBase.Add(3 * time.Hour)
	binding.Validators.ETag = `"newer"`
	if err := run.frontier.BindHTTPValidators(
		t.Context(),
		source,
		binding,
		binding.ObservedAt,
		"newer",
	); err != nil {
		t.Fatal(err)
	}
	before := retrySchedule(t, run, source)
	delivery := run.unchangedDelivery(settled)
	run.consumer.RecordFetches(&failFirstScheduleRecorder{
		observedRecrawlFetchRecorder: observedRecrawlFetchRecorder{run.frontier}, fail: true,
	})
	run.stream.out <- delivery
	assertConditionalRetrySettlement(t, run.consumer, settled, "ack")
	after, found, err := run.frontier.ValidatorBinding(t.Context(), source)
	if err != nil || !found || after != binding {
		t.Fatalf("newer binding = %+v, present = %t, error = %v", after, found, err)
	}
	if after := retrySchedule(t, run, source); after != before {
		t.Fatalf("schedule after older failure = %+v, want %+v", after, before)
	}
}

func TestFailedValidatorBindingIsRepairedByRedelivery(t *testing.T) {
	run := openRecrawlRetryRun(t)
	settled := make(chan string, 1)
	delivery := run.unchangedDelivery(settled)
	run.consumer.RecordFetches(newValidatedRecrawlFetchRecorder(conditionalRecrawl{
		frontier:  run.frontier,
		documents: &failFirstDocumentRead{DocumentDirectory: run.directory, fail: true},
	}))
	run.engine.rejectWrites = true
	run.stream.out <- delivery
	assertConditionalRetrySettlement(t, run.consumer, settled, "nak")
	binding, found, err := run.frontier.ValidatorBinding(t.Context(), delivery.Batch.SourceURL)
	if err != nil || found {
		t.Fatalf("binding after failed read = %+v, present = %t, error = %v", binding, found, err)
	}
	run.reopen(t)
	run.stream.out <- delivery
	assertConditionalRetrySettlement(t, run.consumer, settled, "ack")
	binding, found, err = run.frontier.ValidatorBinding(t.Context(), delivery.Batch.SourceURL)
	if err != nil || !found || !binding.Revision.Matches(run.revision) ||
		binding.Validators.ETag != `"new"` || !binding.ObservedAt.Equal(delivery.Batch.ObservedAt) {
		t.Fatalf("binding after retry = %+v, present = %t, error = %v", binding, found, err)
	}
	assertRetryDeadline(t, run.frontier, delivery.Batch.Document.FetchedAt.Add(90*time.Minute))
}

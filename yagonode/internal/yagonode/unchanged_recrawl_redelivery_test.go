package yagonode

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/crawlresults"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/recrawlfrontier"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type failedObservationReadEngine struct {
	*ctrlEngine
	failObservation bool
	failSchedule    bool
}

func (e *failedObservationReadEngine) Update(
	ctx context.Context,
	apply func(vault.EngineTxn) error,
) error {
	return e.ctrlEngine.Update(ctx, func(tx vault.EngineTxn) error {
		return apply(failedObservationReadTxn{
			EngineTxn: tx, fail: e.failObservation, failSchedule: e.failSchedule,
		})
	})
}

func (e *failedObservationReadEngine) View(
	ctx context.Context,
	read func(vault.EngineTxn) error,
) error {
	return e.ctrlEngine.View(ctx, func(tx vault.EngineTxn) error {
		return read(failedObservationReadTxn{EngineTxn: tx})
	})
}

type failedObservationReadTxn struct {
	vault.EngineTxn
	fail         bool
	failSchedule bool
}

func (t failedObservationReadTxn) Bucket(name vault.Name) vault.EngineBucket {
	bucket := t.EngineTxn.Bucket(name)
	if t.fail && name == "crawl_url_observations" {
		return failedObservationReadBucket{EngineBucket: bucket}
	}
	if t.failSchedule && name == "recrawl_records" {
		return failedScheduleWriteBucket{EngineBucket: bucket}
	}
	return orderedTestBucket{EngineBucket: bucket}
}

type failedScheduleWriteBucket struct {
	vault.EngineBucket
}

func (failedScheduleWriteBucket) Put(vault.Key, []byte) error {
	return errors.New("test schedule write failure")
}

type orderedTestBucket struct {
	vault.EngineBucket
}

func (b orderedTestBucket) LastKey() (vault.Key, error) {
	var last vault.Key
	err := b.Scan(nil, func(key vault.Key, _ []byte) (bool, error) {
		if last == nil || string(key) > string(last) {
			last = append(last[:0], key...)
		}
		return true, nil
	})
	if err != nil {
		return nil, fmt.Errorf("scan test bucket: %w", err)
	}
	return last, nil
}

type failedObservationReadBucket struct {
	vault.EngineBucket
}

func (failedObservationReadBucket) ReadValue(vault.Key) ([]byte, bool, error) {
	return nil, false, errors.New("test observation read failure")
}

func TestUnchangedRecrawlRedeliveryKeepsOneIntervalGrowth(t *testing.T) {
	day := 24 * time.Hour
	for _, tc := range []struct {
		name     string
		interval time.Duration
	}{
		{name: "short interval", interval: time.Hour},
		{name: "long interval", interval: 60 * day},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkUnchangedRecrawlRedelivery(t, tc.interval)
		})
	}
}

func checkUnchangedRecrawlRedelivery(t *testing.T, interval time.Duration) {
	t.Helper()
	engine := &failedObservationReadEngine{ctrlEngine: newCtrlEngine()}
	storage, err := vault.New(engine)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	frontier, err := recrawlfrontier.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	directory, documentVault, err := documentstore.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	history, err := crawlresults.OpenURLObservationHistory(storage)
	if err != nil {
		t.Fatal(err)
	}
	stream := &redirectTestStream{out: make(chan crawlresults.IngestDelivery, 1)}
	consumer := crawlresults.NewIngestConsumer(
		stream,
		documentVault,
		documentLineageTestURLReceiver{},
		documentLineageTestPostingReceiver{},
	)
	consumer.RecordFetches(observedRecrawlFetchRecorder{frontier})
	consumer.OrderObservations(history)
	profile := yagocrawlcontract.CrawlProfile{Handle: "profile", RecrawlIfOlder: interval}
	runner := recrawlDeliveryRunner{stream: stream, consumer: consumer, profile: &profile}
	const page = "https://example.test/unchanged"
	first := runtimeRedirectBatch(page, "first", conditionalBase)
	first.ProfileHandle = profile.Handle
	runner.deliver(t, first, "ack")
	assertScheduleWriteFailure(t, runner, engine, directory, frontier)
	unchanged := first
	unchanged.ObservationID = "unchanged"
	unchanged.ObservedAt = conditionalBase.Add(interval)
	unchanged.Document.FetchedAt = unchanged.ObservedAt
	engine.failObservation = true
	for attempt := 0; attempt < 20; attempt++ {
		runner.deliver(t, unchanged, "nak")
		if attempt == 0 {
			due, err := frontier.ClaimDue(t.Context(), unchanged.ObservedAt.Add(interval), 1)
			if err != nil || len(due) != 0 {
				t.Fatalf("single unchanged delivery: due=%+v error=%v", due, err)
			}
		}
	}
	engine.failObservation = false
	runner.deliver(t, unchanged, "ack")
	for _, check := range []struct {
		when time.Time
		want int
	}{
		{unchanged.ObservedAt.Add(interval + interval/2 - time.Nanosecond), 0},
		{unchanged.ObservedAt.Add(interval + interval/2), 1},
	} {
		due, err := frontier.ClaimDue(t.Context(), check.when, 1)
		if err != nil || len(due) != check.want || (len(due) == 1 && due[0].URL != page) {
			t.Fatalf("due at %v = %+v, error = %v, want %d", check.when, due, err, check.want)
		}
	}
}

func assertScheduleWriteFailure(
	t *testing.T,
	runner recrawlDeliveryRunner,
	engine *failedObservationReadEngine,
	directory documentstore.DocumentDirectory,
	frontier *recrawlfrontier.Frontier,
) {
	t.Helper()
	engine.failSchedule = true
	unscheduled := runtimeRedirectBatch(
		"https://example.test/unscheduled", "write-failure", conditionalBase,
	)
	unscheduled.ProfileHandle = runner.profile.Handle
	runner.deliver(t, unscheduled, "ack")
	engine.failSchedule = false
	stored, found, err := directory.Document(t.Context(), unscheduled.SourceURL)
	if err != nil || !found || stored.NormalizedURL != unscheduled.SourceURL {
		t.Fatalf(
			"document after schedule failure = %+v, present = %t, error = %v",
			stored,
			found,
			err,
		)
	}
	if due, err := frontier.ClaimDue(
		t.Context(), conditionalBase.Add(runner.profile.RecrawlIfOlder), 10,
	); err != nil || len(due) != 1 || due[0].URL != "https://example.test/unchanged" {
		t.Fatalf("due after schedule failure = %+v, error = %v", due, err)
	}
}

type recrawlDeliveryRunner struct {
	stream   *redirectTestStream
	consumer *crawlresults.IngestConsumer
	profile  *yagocrawlcontract.CrawlProfile
}

func (r recrawlDeliveryRunner) deliver(
	t *testing.T,
	batch yagocrawlcontract.IngestBatch,
	want string,
) {
	t.Helper()
	settled := make(chan string, 1)
	delivery := redirectSettlingDelivery(batch, settled)
	delivery.CrawlProfile = r.profile
	r.stream.out <- delivery
	stop := runRedirectConsumer(t, r.consumer)
	outcome := awaitRedirectSettlement(t, settled)
	stop()
	if outcome != want {
		t.Fatalf("settlement = %q, want %q", outcome, want)
	}
}

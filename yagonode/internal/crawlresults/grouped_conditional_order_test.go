package crawlresults_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/crawlresults"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

type orderedDocumentReceiver struct {
	calls *[]string
}

func (r orderedDocumentReceiver) Receive(
	_ context.Context,
	_ []documentstore.Document,
) (documentstore.Receipt, error) {
	*r.calls = append(*r.calls, "document")
	return documentstore.Receipt{}, nil
}

func TestUnrelatedNotModifiedSettlesBeforeDocumentWrite(t *testing.T) {
	for _, notModifiedFirst := range []bool{false, true} {
		t.Run(
			map[bool]string{false: "document first", true: "not modified first"}[notModifiedFirst],
			func(t *testing.T) {
				stream := &fakeStream{out: make(chan crawlresults.IngestDelivery, 3)}
				var calls []string
				consumer := crawlresults.NewIngestConsumer(
					stream,
					orderedDocumentReceiver{calls: &calls},
					&recordingURLReceiver{},
					&recordingPostingReceiver{},
				)
				consumer.RecordConditionalRecrawl(&scriptedConditionalRecrawl{recorded: true})
				settled := make(chan string, 3)
				fast := settlingDelivery(notModifiedBatch("https://example.test/fast"), settled)
				fast.AckRecordedNotModified = func(context.Context) error {
					calls = append(calls, "not modified")
					settled <- "recorded"
					return nil
				}
				conflict := notModifiedBatch("https://example.test/conflict")
				full := validatedDocumentBatch(conflict.SourceURL)
				if notModifiedFirst {
					stream.out <- fast
					stream.out <- settlingDelivery(conflict, settled)
					stream.out <- settlingDelivery(full, settled)
				} else {
					stream.out <- settlingDelivery(full, settled)
					stream.out <- settlingDelivery(conflict, settled)
					stream.out <- fast
				}
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan struct{})
				go func() { consumer.Run(ctx); close(done) }()
				for range 3 {
					awaitSettlement(t, settled)
				}
				cancel()
				<-done
				if len(calls) != 2 || calls[0] != "not modified" || calls[1] != "document" {
					t.Fatalf(
						"calls = %v, want not-modified acknowledgement before document write",
						calls,
					)
				}
			},
		)
	}
}

func TestRedirectTargetNotModifiedKeepsFastPath(t *testing.T) {
	for _, conflict := range []bool{false, true} {
		for _, notModifiedFirst := range []bool{false, true} {
			name := map[bool]string{false: "unrelated", true: "target"}[conflict] + "/" +
				map[bool]string{false: "redirect first", true: "not modified first"}[notModifiedFirst]
			t.Run(name, func(t *testing.T) {
				verifyRedirectTargetNotModified(t, conflict, notModifiedFirst)
			})
		}
	}
}

func verifyRedirectTargetNotModified(t *testing.T, conflict, notModifiedFirst bool) {
	t.Helper()
	stream := &fakeStream{out: make(chan crawlresults.IngestDelivery, 2)}
	var calls []string
	consumer := crawlresults.NewIngestConsumer(
		stream,
		orderedDocumentReceiver{calls: &calls},
		&recordingURLReceiver{},
		&recordingPostingReceiver{},
	)
	consumer.RecordConditionalRecrawl(&scriptedConditionalRecrawl{recorded: true})
	settled := make(chan string, 2)
	redirect := validatedDocumentBatch("https://example.test/target")
	redirect.RedirectSourceURL = "https://example.test/requested"
	source := "https://example.test/unrelated"
	if conflict {
		source = redirect.SourceURL
	}
	notModified := settlingDelivery(notModifiedBatch(source), settled)
	notModified.AckRecordedNotModified = func(context.Context) error {
		calls = append(calls, "not modified")
		settled <- "recorded"
		return nil
	}
	if notModifiedFirst {
		stream.out <- notModified
		stream.out <- settlingDelivery(redirect, settled)
	} else {
		stream.out <- settlingDelivery(redirect, settled)
		stream.out <- notModified
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { consumer.Run(ctx); close(done) }()
	for range 2 {
		awaitSettlement(t, settled)
	}
	cancel()
	<-done
	want := []string{"not modified", "document"}
	if !slices.Equal(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
}

func TestConflictingNotModifiedSettlesBeforeStorage(t *testing.T) {
	for _, refused := range []bool{false, true} {
		t.Run(map[bool]string{false: "admitted", true: "refused"}[refused], func(t *testing.T) {
			verifyConflictingNotModifiedBeforeStorage(t, refused)
		})
	}
}

func verifyConflictingNotModifiedBeforeStorage(t *testing.T, refused bool) {
	t.Helper()
	stream := &fakeStream{out: make(chan crawlresults.IngestDelivery, 3)}
	var calls []string
	consumer := crawlresults.NewIngestConsumer(
		stream,
		orderedDocumentReceiver{calls: &calls},
		&recordingURLReceiver{},
		&recordingPostingReceiver{},
	)
	consumer.RecordConditionalRecrawl(&scriptedConditionalRecrawl{recorded: true})
	if refused {
		consumer.AdmitGrowth(&fixedExternalGrowthAdmission{})
	}
	settled := make(chan string, 3)
	source := "https://example.test/ordered-page"
	full := validatedDocumentBatch(source)
	full.ObservedAt = time.Date(2026, 11, 3, 8, 0, 0, 0, time.UTC)
	full.Document.FetchedAt = full.ObservedAt
	fullDelivery := settlingDelivery(full, settled)
	fullDelivery.Ack = orderedSettlement(&calls, settled, "ack", "ack")
	fullDelivery.Nak = orderedSettlement(&calls, settled, "nak", "nak")
	late := notModifiedBatch(source)
	late.ObservationID = "later"
	late.ObservedAt = full.ObservedAt.Add(-time.Minute)
	early := notModifiedBatch(source)
	early.ObservationID = "earlier"
	early.ObservedAt = late.ObservedAt.Add(-time.Minute)
	lateDelivery := settlingDelivery(late, settled)
	lateDelivery.AckRecordedNotModified = orderedSettlement(&calls, settled, "late", "recorded")
	lateDelivery.Nak = orderedSettlement(&calls, settled, "late nak", "nak")
	earlyDelivery := settlingDelivery(early, settled)
	earlyDelivery.AckRecordedNotModified = orderedSettlement(&calls, settled, "early", "recorded")
	earlyDelivery.Nak = orderedSettlement(&calls, settled, "early nak", "nak")
	stream.out <- lateDelivery
	stream.out <- fullDelivery
	stream.out <- earlyDelivery
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { consumer.Run(ctx); close(done) }()
	for range 3 {
		awaitSettlement(t, settled)
	}
	cancel()
	<-done
	want := []string{"late", "early", "document", "ack"}
	if refused {
		want = []string{"late", "early", "nak"}
	}
	if !slices.Equal(calls, want) {
		t.Fatalf("settlement order = %v, want %v", calls, want)
	}
}

func orderedSettlement(
	calls *[]string, settled chan<- string, name, outcome string,
) func(context.Context) error {
	return func(context.Context) error {
		*calls = append(*calls, name)
		settled <- outcome
		return nil
	}
}

type fixedExternalGrowthAdmission struct{}

func (*fixedExternalGrowthAdmission) CheckGrowth() error { return errors.New("test storage pressure") }

func TestGroupedSameSourceNotModifiedSettlements(t *testing.T) {
	for _, tc := range []struct {
		name        string
		conditional scriptedConditionalRecrawl
		fallback    bool
		want        string
	}{
		{name: "recorded", conditional: scriptedConditionalRecrawl{recorded: true}, want: "recorded"},
		{name: "refused", want: "ack"},
		{name: "recorded without callback", conditional: scriptedConditionalRecrawl{recorded: true}, fallback: true, want: "ack"},
		{name: "recording error", conditional: scriptedConditionalRecrawl{recordErr: errors.New("test vault failure")}, want: "nak"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := newConditionalConsumerRun(&tc.conditional)
			source := "https://example.test/ordered-page"
			full := validatedDocumentBatch(source)
			full.ObservedAt = time.Date(2026, 11, 3, 8, 0, 0, 0, time.UTC)
			full.Document.FetchedAt = full.ObservedAt
			settled := make(chan string, 2)
			delivery := settlingDelivery(notModifiedBatch(source), settled)
			if tc.fallback {
				delivery.AckRecordedNotModified = nil
			}
			run.absorb(t, delivery, settlingDelivery(full, settled))
			if outcome := awaitSettlement(t, settled); outcome != tc.want {
				t.Fatalf("not-modified settlement = %q, want %q", outcome, tc.want)
			}
			if outcome := awaitSettlement(t, settled); outcome != "ack" {
				t.Fatalf("full-fetch settlement = %q, want ack", outcome)
			}
			if len(tc.conditional.notModifiedURLs) != 1 ||
				tc.conditional.notModifiedURLs[0] != source {
				t.Fatalf("not-modified observations = %v", tc.conditional.notModifiedURLs)
			}
		})
	}
}

func TestGroupedRepeatedFullFetchesKeepBatchRecording(t *testing.T) {
	stream := &fakeStream{out: make(chan crawlresults.IngestDelivery, 4)}
	consumer := crawlresults.NewIngestConsumer(
		stream, &batchRecordingReceiver{}, &recordingURLReceiver{}, &recordingPostingReceiver{},
	)
	recorder := &profileRecorderProbe{}
	consumer.RecordFetches(recorder)
	consumer.RecordConditionalRecrawl(&scriptedConditionalRecrawl{recorded: true})
	settled := make(chan string, 4)
	stream.out <- settlingDelivery(notModifiedBatch("https://example.test/unchanged"), settled)
	for _, source := range []string{
		"https://example.test/repeated", "https://example.test/repeated", "https://example.test/other",
	} {
		batch := fetchDocBatch(source)
		batch.ProfileHandle = "profile"
		profile := yagocrawlcontract.CrawlProfile{
			Handle:         batch.ProfileHandle,
			RecrawlIfOlder: time.Hour,
		}
		delivery := settlingDelivery(batch, settled)
		delivery.CrawlProfile = &profile
		stream.out <- delivery
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		consumer.Run(ctx)
		close(done)
	}()
	outcomes := map[string]int{}
	for range 4 {
		outcomes[awaitSettlement(t, settled)]++
	}
	cancel()
	<-done
	if outcomes["ack"] != 3 || outcomes["recorded"] != 1 {
		t.Fatalf("settlements = %v", outcomes)
	}
	if recorder.batchProfiles != 1 || recorder.singleProfiles != 0 || len(recorder.profiles) != 2 {
		t.Fatalf("profile recorder = %+v, want one coalesced two-page batch", recorder)
	}
}

func TestGroupedDistinctSourcesKeepBatchRecording(t *testing.T) {
	stream := &fakeStream{out: make(chan crawlresults.IngestDelivery, 3)}
	consumer := crawlresults.NewIngestConsumer(
		stream, &batchRecordingReceiver{}, &recordingURLReceiver{}, &recordingPostingReceiver{},
	)
	recorder := &profileRecorderProbe{}
	consumer.RecordFetches(recorder)
	consumer.RecordConditionalRecrawl(&scriptedConditionalRecrawl{recorded: true})
	settled := make(chan string, 3)
	stream.out <- settlingDelivery(notModifiedBatch("https://example.test/unchanged"), settled)
	for _, source := range []string{"https://example.test/one", "https://example.test/two"} {
		batch := fetchDocBatch(source)
		batch.ProfileHandle = "profile"
		profile := yagocrawlcontract.CrawlProfile{
			Handle:         batch.ProfileHandle,
			RecrawlIfOlder: time.Hour,
		}
		delivery := settlingDelivery(batch, settled)
		delivery.CrawlProfile = &profile
		stream.out <- delivery
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		consumer.Run(ctx)
		close(done)
	}()
	outcomes := map[string]int{}
	for range 3 {
		outcomes[awaitSettlement(t, settled)]++
	}
	cancel()
	<-done
	if outcomes["ack"] != 2 || outcomes["recorded"] != 1 {
		t.Fatalf("settlements = %v", outcomes)
	}
	if recorder.batchProfiles != 1 || recorder.singleProfiles != 0 || len(recorder.profiles) != 2 {
		t.Fatalf("profile recorder = %+v, want one two-page batch", recorder)
	}
}

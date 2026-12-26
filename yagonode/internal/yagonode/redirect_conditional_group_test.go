package yagonode

import (
	"context"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/crawlresults"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/memvault"
	"github.com/D4rk4/yago/yagonode/internal/recrawlfrontier"
)

func TestGroupedRedirectClearsEarlierNotModified(t *testing.T) {
	for _, redirectFirst := range []bool{false, true} {
		t.Run(
			map[bool]string{false: "not-modified first", true: "redirect first"}[redirectFirst],
			func(t *testing.T) { verifyGroupedRedirectClearsEarlierNotModified(t, redirectFirst) },
		)
	}
}

func verifyGroupedRedirectClearsEarlierNotModified(t *testing.T, redirectFirst bool) {
	t.Helper()
	const source = "https://example.test/requested"
	const target = "https://example.test/fetched"
	at := conditionalBase
	storage, err := memvault.Open(0)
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
	profile := yagocrawlcontract.CrawlProfile{Handle: "profile", RecrawlIfOlder: time.Hour}
	if err := frontier.RecordProfile(
		t.Context(), profile, yagocrawlcontract.CrawlOrderPriorityNormal,
	); err != nil {
		t.Fatal(err)
	}
	stream := &redirectTestStream{out: make(chan crawlresults.IngestDelivery, 2)}
	consumer := crawlresults.NewIngestConsumer(
		stream, documents, documentLineageTestURLReceiver{}, documentLineageTestPostingReceiver{},
	)
	conditional := conditionalRecrawl{frontier: frontier, documents: directory}
	consumer.RecordFetches(newValidatedRecrawlFetchRecorder(conditional))
	consumer.RecordConditionalRecrawl(conditional)
	consumer.OrderObservations(history)
	settled := make(chan string, 2)
	revision := seedGroupedConditionalSource(t, stream, consumer, frontier, profile)
	notModifiedDelivery := groupedNotModifiedDelivery(revision, profile.Handle, settled)
	redirect := runtimeRedirectBatch(target, "newer", at.Add(2*time.Minute))
	redirect.RedirectSourceURL = source
	redirect.ProfileHandle = profile.Handle
	redirect.ResponseValidators = firstValidators()
	redirectDelivery := redirectSettlingDelivery(redirect, settled)
	if redirectFirst {
		stream.out <- redirectDelivery
		stream.out <- notModifiedDelivery
	} else {
		stream.out <- notModifiedDelivery
		stream.out <- redirectDelivery
	}
	stop := runRedirectConsumer(t, consumer)
	outcomes := map[string]int{}
	for range 2 {
		outcomes[awaitRedirectSettlement(t, settled)]++
	}
	stop()
	if outcomes["recorded"] != 1 || outcomes["ack"] != 1 {
		t.Fatalf("settlements = %+v, want one recorded and one acknowledgment", outcomes)
	}
	if binding, found, err := frontier.ValidatorBinding(t.Context(), source); err != nil || found {
		t.Fatalf("source binding = %+v, present = %v, error = %v", binding, found, err)
	}
}

func groupedNotModifiedDelivery(
	revision yagocrawlcontract.DocumentRevision,
	profile string,
	settled chan string,
) crawlresults.IngestDelivery {
	batch := notModifiedConditionalPage(revision, conditionalBase.Add(time.Minute), "not-modified")
	batch.SourceURL = "https://example.test/requested"
	batch.ProfileHandle = profile
	delivery := redirectSettlingDelivery(batch, settled)
	delivery.AckRecordedNotModified = func(context.Context) error {
		settled <- "recorded"
		return nil
	}
	return delivery
}

func seedGroupedConditionalSource(
	t *testing.T,
	stream *redirectTestStream,
	consumer *crawlresults.IngestConsumer,
	frontier *recrawlfrontier.Frontier,
	profile yagocrawlcontract.CrawlProfile,
) yagocrawlcontract.DocumentRevision {
	t.Helper()
	const source = "https://example.test/requested"
	first := runtimeRedirectBatch(source, "first", conditionalBase)
	first.ProfileHandle = profile.Handle
	first.ResponseValidators = firstValidators()
	settled := make(chan string, 1)
	stream.out <- redirectSettlingDelivery(first, settled)
	verifyRedirectSettlements(t, consumer, settled, 1)
	binding, found, err := frontier.ValidatorBinding(t.Context(), source)
	if err != nil || !found {
		t.Fatalf("initial binding = %+v, present = %v, error = %v", binding, found, err)
	}
	return binding.Revision
}

func TestGroupedRedirectRemovalPurgesNewestTarget(t *testing.T) {
	for _, removalNewest := range []bool{false, true} {
		for _, removalFirst := range []bool{false, true} {
			name := "redirect newer"
			if removalNewest {
				name = "removal newer"
			}
			if removalFirst {
				name += "/removal first"
			} else {
				name += "/redirect first"
			}
			t.Run(name, func(t *testing.T) {
				verifyGroupedRedirectRemoval(t, removalNewest, removalFirst)
			})
		}
	}
}

func verifyGroupedRedirectRemoval(t *testing.T, removalNewest, removalFirst bool) {
	t.Helper()
	const source = "https://example.test/requested"
	const target = "https://example.test/fetched"
	at := conditionalBase
	vault, err := memvault.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = vault.Close() })
	storage, err := openNodeStorage(t.Context(), vault, "")
	if err != nil {
		t.Fatal(err)
	}
	stream := &redirectTestStream{out: make(chan crawlresults.IngestDelivery, 2)}
	ingest, err := openCrawlIngestRuntime(crawlConfig{}, storage, vault, stream)
	if err != nil {
		t.Fatal(err)
	}
	profile := yagocrawlcontract.CrawlProfile{Handle: "profile", RecrawlIfOlder: time.Hour}
	if err := ingest.frontier.RecordProfile(
		t.Context(),
		profile,
		yagocrawlcontract.CrawlOrderPriorityNormal,
	); err != nil {
		t.Fatal(err)
	}
	live := runtimeRedirectBatch(target, "initial", at)
	live.ProfileHandle = profile.Handle
	settled := make(chan string, 2)
	stream.out <- redirectSettlingDelivery(live, settled)
	verifyRedirectSettlements(t, ingest.consumer, settled, 1)
	redirectAt, removalAt := at.Add(2*time.Minute), at.Add(time.Minute)
	if removalNewest {
		redirectAt, removalAt = removalAt, redirectAt
	}
	redirect := runtimeRedirectBatch(target, "redirect", redirectAt)
	redirect.ProfileHandle = profile.Handle
	redirect.RedirectSourceURL = source
	removed := yagocrawlcontract.IngestBatch{
		SourceURL:     target,
		ProfileHandle: profile.Handle,
		ObservationID: "removed",
		ObservedAt:    removalAt,
		Removed:       true,
	}
	if removalFirst {
		stream.out <- redirectSettlingDelivery(removed, settled)
		stream.out <- redirectSettlingDelivery(redirect, settled)
	} else {
		stream.out <- redirectSettlingDelivery(redirect, settled)
		stream.out <- redirectSettlingDelivery(removed, settled)
	}
	verifyRedirectSettlements(t, ingest.consumer, settled, 2)
	document, found, err := storage.documentDirectory.Document(t.Context(), target)
	if err != nil || found == removalNewest {
		t.Fatalf(
			"target = %+v, present = %v, error = %v, removal newest = %v",
			document,
			found,
			err,
			removalNewest,
		)
	}
	if found && document.ContentHash != redirect.Document.ContentHash {
		t.Fatalf(
			"target content hash = %q, want %q",
			document.ContentHash,
			redirect.Document.ContentHash,
		)
	}
	due, err := ingest.frontier.ClaimDue(t.Context(), at.Add(2*time.Hour), 10)
	if err != nil || len(due) != 2 {
		t.Fatalf("due schedules = %+v, error = %v, want the target and requested source", due, err)
	}
}

package yagonode

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/crawlresults"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/memvault"
	"github.com/D4rk4/yago/yagonode/internal/recrawlfrontier"
)

func TestRedirectClearsExistingSourceValidatorAndSchedulesSource(t *testing.T) {
	const source = "https://example.test/requested"
	const target = "https://example.test/fetched"
	at := conditionalBase
	node := openConditionalRecrawlNode(t, filepath.Join(t.TempDir(), "node.db"), time.Hour)
	original := runtimeRedirectBatch(source, "original", at.Add(-time.Hour))
	original.ResponseValidators = firstValidators()
	if outcome := node.submit(t, original); outcome != "ack" {
		t.Fatalf("original settlement = %q", outcome)
	}
	if _, found, err := node.ingest.frontier.ValidatorBinding(
		t.Context(),
		source,
	); err != nil ||
		!found {
		t.Fatalf("original source binding present = %v, error = %v", found, err)
	}
	batch := runtimeRedirectBatch(target, "redirected", at)
	batch.RedirectSourceURL = source
	batch.ResponseValidators = firstValidators()
	if outcome := node.submit(t, batch); outcome != "ack" {
		t.Fatalf("redirect settlement = %q", outcome)
	}
	for _, url := range []string{source, target} {
		if _, found, err := node.storage.documentDirectory.Document(
			t.Context(),
			url,
		); err != nil ||
			!found {
			t.Fatalf("document %q present = %v, error = %v", url, found, err)
		}
	}
	if binding, found, err := node.ingest.frontier.ValidatorBinding(
		t.Context(),
		source,
	); err != nil ||
		found {
		t.Fatalf(
			"source binding = %+v, present = %v, error = %v, want no binding",
			binding,
			found,
			err,
		)
	}
	if _, found, err := node.ingest.frontier.ValidatorBinding(
		t.Context(),
		target,
	); err != nil ||
		found {
		t.Fatalf("target binding present = %v, error = %v", found, err)
	}
	due, err := node.ingest.frontier.ClaimDue(t.Context(), at.Add(time.Hour), 10)
	if err != nil || len(due) != 1 || due[0].URL != source ||
		due[0].ProfileHandle != node.profile.Handle {
		t.Fatalf("due = %+v, error = %v, want the requested URL", due, err)
	}
}

func TestOrdinaryFetchSchedulesItsOwnURL(t *testing.T) {
	const url = "https://example.test/ordinary"
	at := conditionalBase
	node := openConditionalRecrawlNode(t, filepath.Join(t.TempDir(), "node.db"), time.Hour)
	batch := runtimeRedirectBatch(url, "ordinary", at)
	batch.ResponseValidators = firstValidators()
	if outcome := node.submit(t, batch); outcome != "ack" {
		t.Fatalf("ordinary settlement = %q", outcome)
	}
	binding, found, err := node.ingest.frontier.ValidatorBinding(t.Context(), url)
	if err != nil || !found || binding.DocumentURL != url {
		t.Fatalf("ordinary binding = %+v, present = %v, error = %v", binding, found, err)
	}
	due, err := node.ingest.frontier.ClaimDue(t.Context(), at.Add(time.Hour), 10)
	if err != nil || len(due) != 1 || due[0].URL != url {
		t.Fatalf("due = %+v, error = %v, want the ordinary URL", due, err)
	}
}

func TestRedirectSourceRecrawlIsUnconditional(t *testing.T) {
	const source = "https://example.test/requested"
	const target = "https://example.test/fetched"
	at := conditionalBase
	node := openConditionalRecrawlNode(t, filepath.Join(t.TempDir(), "node.db"), time.Hour)
	batch := runtimeRedirectBatch(target, "redirected", at)
	batch.RedirectSourceURL = source
	batch.ResponseValidators = firstValidators()
	if outcome := node.submit(t, batch); outcome != "ack" {
		t.Fatalf("redirect settlement = %q", outcome)
	}
	if binding, found, err := node.ingest.frontier.ValidatorBinding(
		t.Context(),
		source,
	); err != nil ||
		found {
		t.Fatalf(
			"source binding = %+v, present = %v, error = %v, want no binding",
			binding,
			found,
			err,
		)
	}
	stored, found, err := node.storage.documentDirectory.Document(t.Context(), target)
	if err != nil || !found {
		t.Fatalf("target present = %v, error = %v", found, err)
	}
	notModified := notModifiedConditionalPage(
		storedDocumentRevision(stored),
		at.Add(time.Hour+time.Minute),
		"not-modified",
	)
	notModified.SourceURL = source
	notModified.ResponseValidators = firstValidators()
	if outcome := node.submit(t, notModified); outcome != "ack" {
		t.Fatalf("unsolicited not-modified settlement = %q, want ack", outcome)
	}
	if binding, found, err := node.ingest.frontier.ValidatorBinding(
		t.Context(),
		source,
	); err != nil ||
		found {
		t.Fatalf(
			"source binding = %+v, present = %v, error = %v, want no binding",
			binding,
			found,
			err,
		)
	}
	after, found, err := node.storage.documentDirectory.Document(t.Context(), target)
	if err != nil || !found || !reflect.DeepEqual(after, stored) {
		t.Fatalf(
			"target after not-modified = %+v, present = %v, error = %v, want unchanged document",
			after,
			found,
			err,
		)
	}
	requests := node.dueRequests(t, at.Add(time.Hour))
	if len(requests) != 1 || requests[0].URL != source || requests[0].ConditionalFetch != nil {
		t.Fatalf(
			"requests = %+v, want one unconditional source recrawl at the original due time",
			requests,
		)
	}
}

func TestUnchangedRedirectRecrawlResetsRequestedSchedule(t *testing.T) {
	const source = "https://example.test/requested"
	const target = "https://example.test/fetched"
	at := conditionalBase
	node := openConditionalRecrawlNode(t, filepath.Join(t.TempDir(), "node.db"), time.Hour)
	first := runtimeRedirectBatch(target, "first", at)
	first.RedirectSourceURL = source
	first.ResponseValidators = firstValidators()
	if outcome := node.submit(t, first); outcome != "ack" {
		t.Fatalf("first settlement = %q", outcome)
	}
	next := first
	next.ObservationID = "next"
	next.ObservedAt = at.Add(time.Hour)
	next.Document.FetchedAt = next.ObservedAt
	next.ResponseValidators = &yagocrawlcontract.HTTPValidators{ETag: `"next"`}
	if outcome := node.submit(t, next); outcome != "ack" {
		t.Fatalf("unchanged settlement = %q", outcome)
	}
	stored, found, err := node.storage.documentDirectory.Document(t.Context(), target)
	if err != nil || !found || !stored.FetchedAt.Equal(first.Document.FetchedAt) {
		t.Fatalf("stored target = %+v, present = %v, error = %v", stored, found, err)
	}
	if binding, bound, err := node.ingest.frontier.ValidatorBinding(
		t.Context(),
		source,
	); err != nil ||
		bound {
		t.Fatalf("source binding = %+v, present = %v, error = %v", binding, bound, err)
	}
	early, err := node.ingest.frontier.ClaimDue(
		t.Context(),
		at.Add(2*time.Hour-time.Nanosecond),
		10,
	)
	if err != nil || len(early) != 0 {
		t.Fatalf("early due = %+v, error = %v", early, err)
	}
	due, err := node.ingest.frontier.ClaimDue(t.Context(), at.Add(2*time.Hour), 10)
	if err != nil || len(due) != 1 || due[0].URL != source {
		t.Fatalf("due = %+v, error = %v, want the redirect source", due, err)
	}
}

func TestChangingRedirectTargetsKeepOneSourceSchedule(t *testing.T) {
	const source = "https://example.test/requested"
	at := conditionalBase
	node := openConditionalRecrawlNode(t, filepath.Join(t.TempDir(), "node.db"), time.Hour)
	targets := []string{
		"https://example.test/first",
		"https://example.test/second",
		"https://example.test/third",
	}
	for index, target := range targets {
		batch := runtimeRedirectBatch(target, target, at.Add(time.Duration(index)*time.Minute))
		batch.RedirectSourceURL = source
		batch.ResponseValidators = firstValidators()
		if outcome := node.submit(t, batch); outcome != "ack" {
			t.Fatalf("redirect %d settlement = %q", index, outcome)
		}
	}
	if binding, found, err := node.ingest.frontier.ValidatorBinding(
		t.Context(),
		source,
	); err != nil ||
		found {
		t.Fatalf("source binding = %+v, present = %v, error = %v", binding, found, err)
	}
	if _, found, err := node.storage.documentDirectory.Document(
		t.Context(),
		targets[len(targets)-1],
	); err != nil ||
		!found {
		t.Fatalf("latest target present = %v, error = %v", found, err)
	}
	due, err := node.ingest.frontier.ClaimDue(t.Context(), at.Add(2*time.Hour), 10)
	if err != nil || len(due) != 1 || due[0].URL != source {
		t.Fatalf("due = %+v, error = %v, want one source schedule", due, err)
	}
}

func TestOlderRedirectToExistingTargetKeepsNewerDocument(t *testing.T) {
	const source = "https://example.test/requested"
	const target = "https://example.test/fetched"
	at := conditionalBase
	node := openConditionalRecrawlNode(t, filepath.Join(t.TempDir(), "node.db"), time.Hour)
	newer := runtimeRedirectBatch(target, "newer", at)
	newer.ResponseValidators = firstValidators()
	if outcome := node.submit(t, newer); outcome != "ack" {
		t.Fatalf("newer target settlement = %q", outcome)
	}
	older := runtimeRedirectBatch(target, "older", at.Add(-time.Minute))
	older.RedirectSourceURL = source
	older.ResponseValidators = &yagocrawlcontract.HTTPValidators{ETag: `"older"`}
	if outcome := node.submit(t, older); outcome != "ack" {
		t.Fatalf("older redirect settlement = %q", outcome)
	}
	stored, found, err := node.storage.documentDirectory.Document(t.Context(), target)
	if err != nil || !found || stored.ContentHash != newer.Document.ContentHash {
		t.Fatalf(
			"target = %+v, present = %v, error = %v, want the newer revision",
			stored,
			found,
			err,
		)
	}
	binding, found, err := node.ingest.frontier.ValidatorBinding(t.Context(), target)
	if err != nil || !found || binding.DocumentURL != target ||
		binding.Validators != *firstValidators() {
		t.Fatalf("target binding = %+v, present = %v, error = %v", binding, found, err)
	}
	due, err := node.ingest.frontier.ClaimDue(t.Context(), at.Add(time.Hour-time.Minute), 10)
	if err != nil || len(due) != 1 || due[0].URL != source {
		t.Fatalf("due = %+v, error = %v, want the redirect source", due, err)
	}
}

func TestOlderDirectFetchDoesNotReplaceNewerRedirectSourceSchedule(t *testing.T) {
	const source = "https://example.test/requested"
	const target = "https://example.test/fetched"
	at := conditionalBase
	node := openConditionalRecrawlNode(t, filepath.Join(t.TempDir(), "node.db"), time.Hour)
	newer := runtimeRedirectBatch(target, "newer", at)
	newer.RedirectSourceURL = source
	newer.ResponseValidators = firstValidators()
	if outcome := node.submit(t, newer); outcome != "ack" {
		t.Fatalf("newer redirect settlement = %q", outcome)
	}
	older := runtimeRedirectBatch(source, "older", at.Add(-time.Minute))
	if outcome := node.submit(t, older); outcome != "ack" {
		t.Fatalf("older direct fetch settlement = %q", outcome)
	}
	if _, found, err := node.storage.documentDirectory.Document(
		t.Context(),
		source,
	); err != nil ||
		found {
		t.Fatalf("older source document present = %v, error = %v", found, err)
	}
	if binding, found, err := node.ingest.frontier.ValidatorBinding(
		t.Context(),
		source,
	); err != nil ||
		found {
		t.Fatalf("source binding = %+v, present = %v, error = %v", binding, found, err)
	}
	early, err := node.ingest.frontier.ClaimDue(t.Context(), at.Add(time.Hour-time.Nanosecond), 10)
	if err != nil || len(early) != 0 {
		t.Fatalf("early due = %+v, error = %v", early, err)
	}
	due, err := node.ingest.frontier.ClaimDue(t.Context(), at.Add(time.Hour), 10)
	if err != nil || len(due) != 1 || due[0].URL != source {
		t.Fatalf("due = %+v, error = %v, want the newer source schedule", due, err)
	}
}

func TestGroupedRedirectSourceDoesNotChangeNewerTargetObservation(t *testing.T) {
	const target = "https://example.test/target"
	const source = "https://example.test/source"
	const destination = "https://example.test/destination"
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
		t.Context(),
		profile,
		yagocrawlcontract.CrawlOrderPriorityNormal,
	); err != nil {
		t.Fatal(err)
	}
	stream := &redirectTestStream{out: make(chan crawlresults.IngestDelivery, 2)}
	consumer := crawlresults.NewIngestConsumer(
		stream,
		documents,
		documentLineageTestURLReceiver{},
		documentLineageTestPostingReceiver{},
	)
	consumer.RecordFetches(observedRecrawlFetchRecorder{frontier})
	consumer.OrderObservations(history)
	newer := runtimeRedirectBatch(target, "newer", at)
	newer.RedirectSourceURL = source
	newer.ProfileHandle = profile.Handle
	older := runtimeRedirectBatch(destination, "older", at.Add(-time.Minute))
	older.RedirectSourceURL = target
	older.ProfileHandle = profile.Handle
	settled := make(chan string, 2)
	stream.out <- redirectSettlingDelivery(newer, settled)
	stream.out <- redirectSettlingDelivery(older, settled)
	verifyRedirectSettlements(t, consumer, settled, 2)
	middle := runtimeRedirectBatch(target, "middle", at.Add(-30*time.Second))
	middle.ProfileHandle = profile.Handle
	stream.out <- redirectSettlingDelivery(middle, settled)
	verifyRedirectSettlements(t, consumer, settled, 1)
	stored, found, err := directory.Document(t.Context(), target)
	if err != nil || !found || stored.ContentHash != newer.Document.ContentHash {
		t.Fatalf(
			"target = %+v, present = %v, error = %v, want the newer revision",
			stored,
			found,
			err,
		)
	}
	due, err := frontier.ClaimDue(t.Context(), at.Add(time.Hour), 10)
	if err != nil || len(due) != 2 || due[0].URL != target || due[1].URL != source {
		t.Fatalf("due = %+v, error = %v, want both redirect sources", due, err)
	}
}

func TestSeparateRedirectSourcesKeepSchedulesAndNewestTarget(t *testing.T) {
	for _, newestFirst := range []bool{false, true} {
		name := "oldest first"
		if newestFirst {
			name = "newest first"
		}
		t.Run(name, func(t *testing.T) {
			verifySeparateRedirectSources(t, newestFirst)
		})
	}
}

func verifySeparateRedirectSources(t *testing.T, newestFirst bool) {
	t.Helper()
	const target = "https://example.test/fetched"
	sources := []string{"https://example.test/first", "https://example.test/second"}
	at := conditionalBase
	node := openConditionalRecrawlNode(t, filepath.Join(t.TempDir(), "node.db"), time.Hour)
	for order := range sources {
		index := order
		if newestFirst {
			index = len(sources) - 1 - order
		}
		batch := runtimeRedirectBatch(
			target,
			sources[index],
			at.Add(time.Duration(index)*time.Minute),
		)
		batch.RedirectSourceURL = sources[index]
		if outcome := node.submit(t, batch); outcome != "ack" {
			t.Fatalf("redirect %d settlement = %q", index, outcome)
		}
	}
	stored, found, err := node.storage.documentDirectory.Document(t.Context(), target)
	if err != nil || !found || stored.ContentHash != "sha256:"+sources[1] {
		t.Fatalf("target = %+v, present = %v, error = %v", stored, found, err)
	}
	for index, source := range sources {
		when := at.Add(time.Hour + time.Duration(index)*time.Minute)
		early, err := node.ingest.frontier.ClaimDue(t.Context(), when.Add(-time.Nanosecond), 10)
		if err != nil || len(early) != 0 {
			t.Fatalf("early due before source %d = %+v, error = %v", index, early, err)
		}
		due, err := node.ingest.frontier.ClaimDue(t.Context(), when, 10)
		if err != nil || len(due) != 1 || due[0].URL != source {
			t.Fatalf("due for source %d = %+v, error = %v", index, due, err)
		}
	}
}

func TestOlderRedirectDoesNotRestoreRemovedTarget(t *testing.T) {
	const source = "https://example.test/requested"
	const target = "https://example.test/fetched"
	at := conditionalBase
	node := openConditionalRecrawlNode(t, filepath.Join(t.TempDir(), "node.db"), time.Hour)
	live := runtimeRedirectBatch(target, "live", at.Add(-2*time.Minute))
	if outcome := node.submit(t, live); outcome != "ack" {
		t.Fatalf("live settlement = %q", outcome)
	}
	removed := yagocrawlcontract.IngestBatch{
		SourceURL: target, ObservationID: "removed", ObservedAt: at, Removed: true,
	}
	if outcome := node.submit(t, removed); outcome != "ack" {
		t.Fatalf("removal settlement = %q", outcome)
	}
	older := runtimeRedirectBatch(target, "older", at.Add(-time.Minute))
	older.RedirectSourceURL = source
	if outcome := node.submit(t, older); outcome != "ack" {
		t.Fatalf("older redirect settlement = %q", outcome)
	}
	if _, found, err := node.storage.documentDirectory.Document(
		t.Context(),
		target,
	); err != nil ||
		found {
		t.Fatalf("removed target present = %v, error = %v", found, err)
	}
	due, err := node.ingest.frontier.ClaimDue(t.Context(), at.Add(time.Hour-time.Minute), 10)
	if err != nil || len(due) != 2 || due[0].URL != target || due[1].URL != source {
		t.Fatalf("due = %+v, error = %v, want the existing target and redirect source", due, err)
	}
}

func TestGroupedRedirectSourcesDoNotReplayOlderTargetArtifacts(t *testing.T) {
	const target = "https://example.test/fetched"
	const olderSource = "https://example.test/older"
	const newerSource = "https://example.test/newer"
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
		t.Context(),
		profile,
		yagocrawlcontract.CrawlOrderPriorityNormal,
	); err != nil {
		t.Fatal(err)
	}
	stream := &redirectTestStream{out: make(chan crawlresults.IngestDelivery, 2)}
	urls := &redirectArtifactURLs{}
	postings := &redirectArtifactPostings{}
	consumer := crawlresults.NewIngestConsumer(stream, documents, urls, postings)
	consumer.RecordFetches(observedRecrawlFetchRecorder{frontier})
	consumer.OrderObservations(history)
	settled := make(chan string, 2)
	for index, source := range []string{olderSource, newerSource} {
		batch := runtimeRedirectBatch(target, source, at.Add(time.Duration(index)*time.Minute))
		batch.RedirectSourceURL = source
		batch.ProfileHandle = profile.Handle
		batch.Metadata = []yagomodel.URIMetadataRow{
			{Properties: map[string]string{"version": source}},
		}
		batch.Postings = []yagomodel.RWIPosting{{WordHash: yagomodel.WordHash(source)}}
		stream.out <- redirectSettlingDelivery(batch, settled)
	}
	verifyRedirectSettlements(t, consumer, settled, 2)
	stored, found, err := directory.Document(t.Context(), target)
	if err != nil || !found || stored.ContentHash != "sha256:"+newerSource {
		t.Fatalf("target = %+v, present = %v, error = %v", stored, found, err)
	}
	if len(urls.rows) != 1 || urls.rows[0].Properties["version"] != newerSource {
		t.Fatalf("metadata = %+v, want the newer target metadata", urls.rows)
	}
	if len(postings.rows) != 1 || postings.rows[0].WordHash != yagomodel.WordHash(newerSource) {
		t.Fatalf("postings = %+v, want the newer target postings", postings.rows)
	}
}

func TestGroupedOlderRedirectDoesNotRestoreRemovedTarget(t *testing.T) {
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
		t.Context(),
		profile,
		yagocrawlcontract.CrawlOrderPriorityNormal,
	); err != nil {
		t.Fatal(err)
	}
	stream := &redirectTestStream{out: make(chan crawlresults.IngestDelivery, 2)}
	consumer := crawlresults.NewIngestConsumer(
		stream,
		documents,
		documentLineageTestURLReceiver{},
		documentLineageTestPostingReceiver{},
	)
	consumer.RecordFetches(observedRecrawlFetchRecorder{frontier})
	consumer.OrderObservations(history)
	removed := yagocrawlcontract.IngestBatch{
		SourceURL:     target,
		ProfileHandle: profile.Handle,
		ObservationID: "removed",
		ObservedAt:    at,
		Removed:       true,
	}
	older := runtimeRedirectBatch(target, "older", at.Add(-time.Minute))
	older.ProfileHandle = profile.Handle
	older.RedirectSourceURL = source
	settled := make(chan string, 2)
	stream.out <- redirectSettlingDelivery(older, settled)
	stream.out <- redirectSettlingDelivery(removed, settled)
	verifyRedirectSettlements(t, consumer, settled, 2)
	if _, found, err := directory.Document(t.Context(), target); err != nil || found {
		t.Fatalf("removed target present = %v, error = %v", found, err)
	}
	due, err := frontier.ClaimDue(t.Context(), at.Add(time.Hour-time.Minute), 10)
	if err != nil || len(due) != 1 || due[0].URL != source {
		t.Fatalf("due = %+v, error = %v, want the redirect source", due, err)
	}
}

func TestGroupedNewerRedirectSurvivesOlderTargetRemoval(t *testing.T) {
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
		t.Context(),
		profile,
		yagocrawlcontract.CrawlOrderPriorityNormal,
	); err != nil {
		t.Fatal(err)
	}
	stream := &redirectTestStream{out: make(chan crawlresults.IngestDelivery, 2)}
	consumer := crawlresults.NewIngestConsumer(
		stream,
		documents,
		documentLineageTestURLReceiver{},
		documentLineageTestPostingReceiver{},
	)
	consumer.RecordFetches(observedRecrawlFetchRecorder{frontier})
	consumer.OrderObservations(history)
	removed := yagocrawlcontract.IngestBatch{
		SourceURL:     target,
		ProfileHandle: profile.Handle,
		ObservationID: "removed",
		ObservedAt:    at,
		Removed:       true,
	}
	newer := runtimeRedirectBatch(target, "newer", at.Add(time.Minute))
	newer.ProfileHandle = profile.Handle
	newer.RedirectSourceURL = source
	settled := make(chan string, 2)
	stream.out <- redirectSettlingDelivery(newer, settled)
	stream.out <- redirectSettlingDelivery(removed, settled)
	verifyRedirectSettlements(t, consumer, settled, 2)
	stored, found, err := directory.Document(t.Context(), target)
	if err != nil || !found || stored.ContentHash != newer.Document.ContentHash {
		t.Fatalf(
			"target = %+v, present = %v, error = %v, want the newer revision",
			stored,
			found,
			err,
		)
	}
	due, err := frontier.ClaimDue(t.Context(), at.Add(time.Hour+time.Minute), 10)
	if err != nil || len(due) != 1 || due[0].URL != source {
		t.Fatalf("due = %+v, error = %v, want the redirect source", due, err)
	}
}

func TestRedirectReplayAfterUnchangedTargetKeepsSourceSchedule(t *testing.T) {
	const source = "https://example.test/requested"
	const target = "https://example.test/fetched"
	at := conditionalBase
	node := openConditionalRecrawlNode(t, filepath.Join(t.TempDir(), "node.db"), time.Hour)
	first := runtimeRedirectBatch(target, "first", at)
	first.RedirectSourceURL = source
	if outcome := node.submit(t, first); outcome != "ack" {
		t.Fatalf("first redirect settlement = %q", outcome)
	}
	unchanged := first
	unchanged.RedirectSourceURL = ""
	unchanged.ObservationID = "unchanged"
	unchanged.ObservedAt = at.Add(time.Minute)
	unchanged.Document.FetchedAt = unchanged.ObservedAt
	if outcome := node.submit(t, unchanged); outcome != "ack" {
		t.Fatalf("unchanged target settlement = %q", outcome)
	}
	if outcome := node.submit(t, first); outcome != "ack" {
		t.Fatalf("redirect replay settlement = %q", outcome)
	}
	due, err := node.ingest.frontier.ClaimDue(t.Context(), at.Add(time.Hour), 10)
	if err != nil || len(due) != 1 || due[0].URL != source {
		t.Fatalf("due = %+v, error = %v, want the redirect source", due, err)
	}
}

func TestOlderRedirectDoesNotReplaceNewerSourceSchedule(t *testing.T) {
	const source = "https://example.test/requested"
	const target = "https://example.test/fetched"
	at := conditionalBase
	node := openConditionalRecrawlNode(t, filepath.Join(t.TempDir(), "node.db"), time.Hour)
	newer := runtimeRedirectBatch(source, "newer", at)
	newer.ResponseValidators = firstValidators()
	if outcome := node.submit(t, newer); outcome != "ack" {
		t.Fatalf("newer source settlement = %q", outcome)
	}
	older := runtimeRedirectBatch(target, "older", at.Add(-time.Minute))
	older.RedirectSourceURL = source
	older.ResponseValidators = &yagocrawlcontract.HTTPValidators{ETag: `"older"`}
	if outcome := node.submit(t, older); outcome != "ack" {
		t.Fatalf("older redirect settlement = %q", outcome)
	}
	binding, found, err := node.ingest.frontier.ValidatorBinding(t.Context(), source)
	if err != nil || !found || binding.DocumentURL != source ||
		binding.Validators != *firstValidators() {
		t.Fatalf("source binding = %+v, present = %v, error = %v", binding, found, err)
	}
	early, err := node.ingest.frontier.ClaimDue(t.Context(), at.Add(time.Hour-time.Nanosecond), 10)
	if err != nil || len(early) != 0 {
		t.Fatalf("early due = %+v, error = %v", early, err)
	}
	due, err := node.ingest.frontier.ClaimDue(t.Context(), at.Add(time.Hour), 10)
	if err != nil || len(due) != 1 || due[0].URL != source {
		t.Fatalf("due = %+v, error = %v, want the newer source schedule", due, err)
	}
}

func TestGroupedRedirectSourcesKeepTheirProfilesAndFetchTimes(t *testing.T) {
	for _, newestFirst := range []bool{false, true} {
		name := "oldest first"
		if newestFirst {
			name = "newest first"
		}
		t.Run(name, func(t *testing.T) {
			verifyGroupedRedirectSourceSchedules(t, newestFirst)
		})
	}
}

func verifyGroupedRedirectSourceSchedules(t *testing.T, newestFirst bool) {
	t.Helper()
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
	stream := &redirectTestStream{out: make(chan crawlresults.IngestDelivery, 2)}
	consumer := crawlresults.NewIngestConsumer(
		stream,
		documents,
		documentLineageTestURLReceiver{},
		documentLineageTestPostingReceiver{},
	)
	conditional := conditionalRecrawl{frontier: frontier, documents: directory}
	consumer.RecordFetches(newValidatedRecrawlFetchRecorder(conditional))
	consumer.RecordConditionalRecrawl(conditional)
	consumer.OrderObservations(history)
	profiles := []yagocrawlcontract.CrawlProfile{
		{Handle: "profile-first", RecrawlIfOlder: 2 * time.Hour},
		{Handle: "profile-second", RecrawlIfOlder: 3 * time.Hour},
	}
	sources := []string{"https://example.test/first", "https://example.test/second"}
	settled := make(chan string, 2)
	for _, profile := range profiles {
		if err := frontier.RecordProfile(
			t.Context(),
			profile,
			yagocrawlcontract.CrawlOrderPriorityNormal,
		); err != nil {
			t.Fatal(err)
		}
	}
	for order := range sources {
		index := order
		if newestFirst {
			index = len(sources) - 1 - order
		}
		when := at.Add(time.Duration(index) * 10 * time.Minute)
		batch := runtimeRedirectBatch(target, sources[index], when)
		batch.RedirectSourceURL = sources[index]
		batch.ProfileHandle = profiles[index].Handle
		batch.Document.ExtractedText = sources[index]
		batch.Document.ContentHash = "sha256:" + sources[index]
		batch.ResponseValidators = firstValidators()
		delivery := redirectSettlingDelivery(batch, settled)
		delivery.CrawlProfile = &profiles[index]
		stream.out <- delivery
	}
	verifyRedirectSettlements(t, consumer, settled, len(sources))
	stored, found, err := directory.Document(t.Context(), target)
	if err != nil || !found || stored.ContentHash != "sha256:"+sources[1] {
		t.Fatalf(
			"stored target = %+v, present = %v, error = %v, want the newer revision",
			stored,
			found,
			err,
		)
	}
	verifyRedirectSourcesUnbound(t, frontier, sources)
	verifyGroupedRedirectDueTimes(t, frontier, sources, profiles, at)
}

func verifyRedirectSourcesUnbound(
	t *testing.T,
	frontier *recrawlfrontier.Frontier,
	sources []string,
) {
	t.Helper()
	for _, source := range sources {
		if binding, found, err := frontier.ValidatorBinding(
			t.Context(),
			source,
		); err != nil ||
			found {
			t.Fatalf("source binding = %+v, present = %v, error = %v", binding, found, err)
		}
	}
}

func verifyGroupedRedirectDueTimes(
	t *testing.T,
	frontier *recrawlfrontier.Frontier,
	sources []string,
	profiles []yagocrawlcontract.CrawlProfile,
	at time.Time,
) {
	t.Helper()
	for index, when := range []time.Time{at.Add(2 * time.Hour), at.Add(3*time.Hour + 10*time.Minute)} {
		early, err := frontier.ClaimDue(context.Background(), when.Add(-time.Nanosecond), 10)
		if err != nil || len(early) != 0 {
			t.Fatalf("early due before source %d = %+v, error = %v", index, early, err)
		}
		due, err := frontier.ClaimDue(context.Background(), when, 10)
		if err != nil || len(due) != 1 || due[0].URL != sources[index] ||
			due[0].ProfileHandle != profiles[index].Handle {
			t.Fatalf("due for source %d = %+v, error = %v", index, due, err)
		}
	}
}

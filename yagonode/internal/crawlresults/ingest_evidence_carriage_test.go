package crawlresults_test

import (
	"context"
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/crawlresults"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/memvault"
	"github.com/D4rk4/yago/yagonode/internal/urlmeta"
)

type evidenceMutatingDocuments struct {
	calls int
}

func (r *evidenceMutatingDocuments) Receive(
	_ context.Context,
	documents []documentstore.Document,
) (documentstore.Receipt, error) {
	r.calls++
	for _, document := range documents {
		if len(document.Headings) != 0 {
			document.Headings[0] = "changed"
		}
		if len(document.Outlinks) != 0 {
			document.Outlinks[0] = "changed"
		}
		if document.Metadata != nil {
			document.Metadata["field"] = "changed"
		}
	}
	return documentstore.Receipt{}, nil
}

type evidenceReservedDocuments struct {
	documentstore.DocumentLineageReserver
	documentstore.ReservedCanonicalDocumentDirectory
	documentstore.ReservedSubmittedRevisionDirectory
	mutating evidenceMutatingDocuments
}

func (r *evidenceReservedDocuments) Receive(
	ctx context.Context,
	documents []documentstore.Document,
) (documentstore.Receipt, error) {
	return r.mutating.Receive(ctx, documents)
}

func TestOriginalEvidenceSurvivesReservedDocumentReceiver(t *testing.T) {
	for _, test := range []struct {
		name    string
		grouped bool
	}{{name: "single"}, {name: "group", grouped: true}} {
		t.Run(test.name, func(t *testing.T) {
			verifyReservedEvidenceReceiver(t, test.grouped)
		})
	}
}

func verifyReservedEvidenceReceiver(t *testing.T, grouped bool) {
	t.Helper()
	storage, err := memvault.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	_, receiver, err := documentstore.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	documents := &evidenceReservedDocuments{
		DocumentLineageReserver:            receiver.(documentstore.DocumentLineageReserver),
		ReservedCanonicalDocumentDirectory: receiver.(documentstore.ReservedCanonicalDocumentDirectory),
		ReservedSubmittedRevisionDirectory: receiver.(documentstore.ReservedSubmittedRevisionDirectory),
	}
	postings := &artifactPostingReceiver{}
	stream := &fakeStream{out: make(chan crawlresults.IngestDelivery, 2)}
	consumer := crawlresults.NewIngestConsumer(stream, documents, &recordingURLReceiver{}, postings)
	consumer.OrderObservations(evidenceCarriageHistory(t))
	batch := evidenceCarriageBatch(t, "https://example.org/page")
	retry := evidenceCarriageBatch(t, batch.SourceURL)
	first := make(chan string, 2)
	stream.out <- settlingDelivery(batch, first)
	var companion chan string
	if grouped {
		companion = make(chan string, 2)
		stream.out <- settlingDelivery(metaOnlyBatch("https://example.org/other"), companion)
	}
	stop := runEvidenceGroup(t, consumer)
	if got := awaitSettlement(t, first); got != "ack" {
		stop()
		t.Fatalf("first settlement = %q, want ack", got)
	}
	if grouped {
		if got := awaitSettlement(t, companion); got != "ack" {
			stop()
			t.Fatalf("companion settlement = %q, want ack", got)
		}
	}
	if got := settleObservation(t, stream.out, retry, nil); got != "ack" {
		stop()
		t.Fatalf("identical retry = %q, want ack", got)
	}
	stop()
	if documents.mutating.calls != 1 || len(postings.postings) != 1 ||
		postings.postings[0].Properties["field"] != "original" ||
		batch.Document.Metadata["field"] != "original" ||
		batch.Document.Headings[0] != "heading" ||
		batch.Document.Outlinks[0] != "https://example.org/link" {
		t.Fatalf("reserved receiver changed input or posting: writes=%d posting=%#v document=%#v",
			documents.mutating.calls, postings.postings, batch.Document)
	}
}

type evidenceMutatingValidators struct{}

func (evidenceMutatingValidators) RecordResponseValidators(
	_ context.Context,
	observation crawlresults.ResponseValidatorObservation,
) error {
	observation.ResponseValidators.ETag = `"changed"`
	return nil
}

func (evidenceMutatingValidators) RecordNotModifiedObservation(
	context.Context,
	crawlresults.NotModifiedObservation,
) (bool, error) {
	return false, nil
}

type evidenceMutatingURLs struct{}

func (evidenceMutatingURLs) Receive(
	_ context.Context,
	rows []yagomodel.URIMetadataRow,
) (urlmeta.Receipt, error) {
	for _, row := range rows {
		if row.Properties != nil {
			row.Properties["field"] = "changed"
		}
	}
	return urlmeta.Receipt{}, nil
}

func evidenceCarriageHistory(t *testing.T) *crawlresults.URLObservationHistory {
	t.Helper()
	storage, err := memvault.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	history, err := crawlresults.OpenURLObservationHistory(storage)
	if err != nil {
		t.Fatal(err)
	}
	return history
}

func evidenceCarriageBatch(t *testing.T, sourceURL string) yagocrawlcontract.IngestBatch {
	t.Helper()
	at := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	batch := observationBatch("stable", at, false)
	batch.SourceURL = sourceURL
	batch.Document.NormalizedURL = sourceURL
	owner, err := yagomodel.HashURL(sourceURL)
	if err != nil {
		t.Fatal(err)
	}
	shared := map[string]string{yagomodel.ColURLHash: owner.Hash().String(), "field": "original"}
	batch.Document.Metadata = shared
	batch.Document.Headings = []string{"heading"}
	batch.Document.Outlinks = []string{"https://example.org/link"}
	batch.Metadata = []yagomodel.URIMetadataRow{{Properties: shared}}
	batch.Postings = []yagomodel.RWIPosting{{WordHash: "AAAAAAAAAAAA", Properties: shared}}
	return batch
}

func runEvidenceGroup(t *testing.T, consumer *crawlresults.IngestConsumer) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		consumer.Run(ctx)
		close(done)
	}()
	return func() {
		cancel()
		<-done
	}
}

func TestOriginalEvidenceSurvivesMutableReceivers(t *testing.T) {
	for _, test := range []struct {
		name     string
		boundary string
		grouped  bool
	}{
		{name: "document/single", boundary: "document"},
		{name: "document/group", boundary: "document", grouped: true},
		{name: "metadata/single", boundary: "metadata"},
		{name: "metadata/group", boundary: "metadata", grouped: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			verifyMutableEvidenceReceiver(t, test.boundary, test.grouped)
		})
	}
}

func verifyMutableEvidenceReceiver(t *testing.T, boundary string, grouped bool) {
	t.Helper()
	history := evidenceCarriageHistory(t)
	documents := &evidenceMutatingDocuments{}
	recordedDocuments := &recordingDocumentReceiver{}
	var receiver documentstore.DocumentReceiver = documents
	var urls urlmeta.URLReceiver = &recordingURLReceiver{}
	if boundary == "metadata" {
		receiver = recordedDocuments
		urls = evidenceMutatingURLs{}
	}
	postings := &artifactPostingReceiver{}
	stream := &fakeStream{out: make(chan crawlresults.IngestDelivery, 2)}
	consumer := crawlresults.NewIngestConsumer(stream, receiver, urls, postings)
	consumer.OrderObservations(history)
	batch := evidenceCarriageBatch(t, "https://example.org/page")
	retry := evidenceCarriageBatch(t, batch.SourceURL)
	first := make(chan string, 2)
	stream.out <- settlingDelivery(batch, first)
	var companion chan string
	if grouped {
		companion = make(chan string, 2)
		stream.out <- settlingDelivery(metaOnlyBatch("https://example.org/other"), companion)
	}
	stop := runEvidenceGroup(t, consumer)
	defer stop()
	if got := awaitSettlement(t, first); got != "ack" {
		t.Fatalf("first settlement = %q, want ack", got)
	}
	if grouped {
		if got := awaitSettlement(t, companion); got != "ack" {
			t.Fatalf("companion settlement = %q, want ack", got)
		}
	}
	if len(postings.postings) != 1 || postings.postings[0].Properties["field"] != "original" {
		t.Fatalf("posting = %#v, want original property", postings.postings)
	}
	if batch.Document.Metadata["field"] != "original" ||
		batch.Document.Headings[0] != "heading" ||
		batch.Document.Outlinks[0] != "https://example.org/link" {
		t.Fatalf("receiver changed input document: %#v", batch.Document)
	}
	if got := settleObservation(t, stream.out, retry, nil); got != "ack" {
		t.Fatalf("identical retry = %q, want ack", got)
	}
	changed := evidenceCarriageBatch(t, batch.SourceURL)
	changed.Document.Title = "different"
	if got := settleObservation(t, stream.out, changed, nil); got != "nak" {
		t.Fatalf("changed retry = %q, want nak", got)
	}
	writes := documents.calls + recordedDocuments.calls
	if writes != 1 {
		t.Fatalf("document writes = %d, want one", writes)
	}
}

func TestOriginalEvidenceSurvivesValidatorMutation(t *testing.T) {
	documents := &recordingDocumentReceiver{}
	stream := &fakeStream{out: make(chan crawlresults.IngestDelivery)}
	consumer := crawlresults.NewIngestConsumer(
		stream,
		documents,
		&recordingURLReceiver{},
		&recordingPostingReceiver{},
	)
	consumer.OrderObservations(evidenceCarriageHistory(t))
	consumer.RecordConditionalRecrawl(evidenceMutatingValidators{})
	stop := runEvidenceGroup(t, consumer)
	defer stop()
	original := evidenceCarriageBatch(t, "https://example.org/page")
	original.ResponseValidators = &yagocrawlcontract.HTTPValidators{ETag: `"original"`}
	retry := evidenceCarriageBatch(t, original.SourceURL)
	retry.ResponseValidators = &yagocrawlcontract.HTTPValidators{ETag: `"original"`}
	if got := settleObservation(t, stream.out, original, nil); got != "ack" {
		t.Fatalf("first settlement = %q, want ack", got)
	}
	if got := settleObservation(t, stream.out, retry, nil); got != "ack" {
		t.Fatalf("identical retry = %q, want ack", got)
	}
	if original.ResponseValidators.ETag != `"original"` {
		t.Fatalf("validator changed: %#v", original.ResponseValidators)
	}
	if documents.calls != 1 {
		t.Fatalf("document writes = %d, want one", documents.calls)
	}
}

func TestAdmittedGroupRejectsConflictingNonwinningEvidence(t *testing.T) {
	history := evidenceCarriageHistory(t)
	documents := &recordingDocumentReceiver{}
	urls := &recordingURLReceiver{}
	postings := &recordingPostingReceiver{}
	stream := &fakeStream{out: make(chan crawlresults.IngestDelivery, 3)}
	consumer := crawlresults.NewIngestConsumer(stream, documents, urls, postings)
	consumer.OrderObservations(history)
	older := evidenceCarriageBatch(t, "https://example.org/page")
	newer := evidenceCarriageBatch(t, older.SourceURL)
	newer.ObservationID = "newer"
	newer.ObservedAt = older.ObservedAt.Add(time.Second)
	conflict := evidenceCarriageBatch(t, older.SourceURL)
	conflict.Document.Title = "different"
	settled := make([]chan string, 3)
	for index, batch := range []yagocrawlcontract.IngestBatch{older, newer, conflict} {
		settled[index] = make(chan string, 2)
		stream.out <- settlingDelivery(batch, settled[index])
	}
	stop := runEvidenceGroup(t, consumer)
	defer stop()
	for index, outcome := range settled {
		if got := awaitSettlement(t, outcome); got != "nak" {
			t.Errorf("delivery %d settlement = %q, want nak", index, got)
		}
	}
	if documents.calls != 0 || urls.calls != 0 || postings.calls != 0 {
		t.Fatalf("writes after conflict = %d/%d/%d", documents.calls, urls.calls, postings.calls)
	}
}

func TestInvalidAdmittedEvidenceStopsGroupBeforeConditionalWrite(t *testing.T) {
	conditional := &scriptedConditionalRecrawl{recorded: true}
	documents := &recordingDocumentReceiver{}
	urls := &recordingURLReceiver{}
	postings := &recordingPostingReceiver{}
	stream := &fakeStream{out: make(chan crawlresults.IngestDelivery, 4)}
	consumer := crawlresults.NewIngestConsumer(stream, documents, urls, postings)
	consumer.OrderObservations(evidenceCarriageHistory(t))
	consumer.RecordConditionalRecrawl(conditional)
	purger := &recordingPurger{}
	consumer.PurgeURLs(purger)
	valid := evidenceCarriageBatch(t, "https://example.org/valid")
	invalid := evidenceCarriageBatch(t, "https://example.org/invalid")
	invalid.Document.DateConfidence = math.NaN()
	conditionalBatch := notModifiedBatch("https://example.org/conditional")
	removal := observationBatch("removed", valid.ObservedAt, true)
	removal.SourceURL = "https://example.org/gone"
	settled := make([]chan string, 4)
	for index, batch := range []yagocrawlcontract.IngestBatch{conditionalBatch, valid, removal, invalid} {
		settled[index] = make(chan string, 2)
		stream.out <- settlingDelivery(batch, settled[index])
	}
	stop := runEvidenceGroup(t, consumer)
	defer stop()
	for index, outcome := range settled {
		if got := awaitSettlement(t, outcome); got != "nak" {
			t.Errorf("delivery %d settlement = %q, want nak", index, got)
		}
		select {
		case extra := <-outcome:
			t.Errorf("delivery %d settled again: %q", index, extra)
		default:
		}
	}
	if len(conditional.notModifiedURLs) != 0 || purger.calls() != 0 ||
		documents.calls != 0 || urls.calls != 0 || postings.calls != 0 {
		t.Fatalf(
			"group mutated before evidence refusal: conditional=%v purge=%d document=%d URL=%d posting=%d",
			conditional.notModifiedURLs,
			purger.calls(),
			documents.calls,
			urls.calls,
			postings.calls,
		)
	}
}

func TestSingleInvalidEvidenceStopsBeforeMutation(t *testing.T) {
	for _, test := range []struct {
		name    string
		removal bool
	}{{name: "document"}, {name: "removal", removal: true}} {
		t.Run(test.name, func(t *testing.T) {
			verifySingleInvalidEvidence(t, test.removal)
		})
	}
}

func verifySingleInvalidEvidence(t *testing.T, removal bool) {
	t.Helper()
	documents := &recordingDocumentReceiver{}
	urls := &recordingURLReceiver{}
	postings := &recordingPostingReceiver{}
	purger := &recordingPurger{}
	stream := &fakeStream{out: make(chan crawlresults.IngestDelivery)}
	consumer := crawlresults.NewIngestConsumer(stream, documents, urls, postings)
	consumer.OrderObservations(evidenceCarriageHistory(t))
	consumer.PurgeURLs(purger)
	batch := evidenceCarriageBatch(t, "https://example.org/page")
	if removal {
		batch = observationBatch("removed", batch.ObservedAt, true)
	}
	invalid := batch
	invalid.Document.DateConfidence = math.NaN()
	stop := runEvidenceGroup(t, consumer)
	if got := settleObservation(t, stream.out, invalid, nil); got != "nak" {
		stop()
		t.Fatalf("invalid settlement = %q, want nak", got)
	}
	stop()
	if documents.calls != 0 || urls.calls != 0 || postings.calls != 0 || purger.calls() != 0 {
		t.Fatalf("invalid evidence reached storage: document=%d URL=%d posting=%d purge=%d",
			documents.calls, urls.calls, postings.calls, purger.calls())
	}
	stop = runEvidenceGroup(t, consumer)
	if got := settleObservation(t, stream.out, batch, nil); got != "ack" {
		stop()
		t.Fatalf("valid settlement = %q, want ack", got)
	}
	stop()
	if removal {
		if purger.calls() != 1 || documents.calls != 0 || urls.calls != 0 || postings.calls != 0 {
			t.Fatalf("valid removal effects = document:%d URL:%d posting:%d purge:%d",
				documents.calls, urls.calls, postings.calls, purger.calls())
		}
		return
	}
	if documents.calls != 1 || urls.calls != 1 || postings.calls != 1 || purger.calls() != 0 {
		t.Fatalf("valid document effects = document:%d URL:%d posting:%d purge:%d",
			documents.calls, urls.calls, postings.calls, purger.calls())
	}
}

func TestRejectedAndUnauthorizedEvidenceDoesNotPoisonAdmittedGroup(t *testing.T) {
	for _, rejection := range []string{"profile", "lease"} {
		t.Run(rejection, func(t *testing.T) {
			documents := &recordingDocumentReceiver{}
			stream := &fakeStream{out: make(chan crawlresults.IngestDelivery, 2)}
			consumer := crawlresults.NewIngestConsumer(
				stream,
				documents,
				&recordingURLReceiver{},
				&recordingPostingReceiver{},
			)
			consumer.OrderObservations(evidenceCarriageHistory(t))
			valid := evidenceCarriageBatch(t, "https://example.org/page")
			valid.ProfileHandle = "owned"
			invalid := evidenceCarriageBatch(t, "https://example.org/other")
			invalid.ProfileHandle = "other"
			invalid.Document.DateConfidence = math.NaN()
			accepted := make(chan string, 2)
			refused := make(chan string, 2)
			first := settlingDelivery(valid, accepted)
			second := settlingDelivery(invalid, refused)
			if rejection == "profile" {
				consumer.CheckOwnership(fakeOwnership{owns: map[string]bool{"owned": true}})
			} else {
				second.AuthorizeLeaseSnapshot = func(context.Context) error { return crawlresults.ErrLeaseLost }
			}
			stream.out <- first
			stream.out <- second
			stop := runEvidenceGroup(t, consumer)
			defer stop()
			if got := awaitSettlement(t, accepted); got != "ack" {
				t.Fatalf("admitted settlement = %q, want ack", got)
			}
			want := "ack"
			if rejection == "lease" {
				want = "lease lost"
			}
			if got := awaitSettlement(t, refused); got != want {
				t.Fatalf("refused settlement = %q, want %q", got, want)
			}
			if documents.calls != 1 {
				t.Fatalf("admitted document writes = %d, want one", documents.calls)
			}
		})
	}
}

type evidenceBoundaryURLs struct {
	rows []yagomodel.URIMetadataRow
}

func (r *evidenceBoundaryURLs) Receive(
	_ context.Context,
	rows []yagomodel.URIMetadataRow,
) (urlmeta.Receipt, error) {
	r.rows = rows
	return urlmeta.Receipt{}, nil
}

func TestIngestReceiverInputsPreserveNilAndEmpty(t *testing.T) {
	for _, empty := range []bool{false, true} {
		name := "nil"
		if empty {
			name = "empty"
		}
		t.Run(name, func(t *testing.T) {
			batch := evidenceCarriageBatch(t, "https://example.org/page")
			batch.Document.Headings = nil
			batch.Document.Outlinks = nil
			batch.Document.Metadata = nil
			batch.Metadata = nil
			if empty {
				batch.Document.Headings = []string{}
				batch.Document.Outlinks = []string{}
				batch.Document.Metadata = map[string]string{}
				batch.Metadata = []yagomodel.URIMetadataRow{}
			}
			documents := &recordingDocumentReceiver{}
			urls := &evidenceBoundaryURLs{}
			stream := &fakeStream{out: make(chan crawlresults.IngestDelivery)}
			consumer := crawlresults.NewIngestConsumer(
				stream,
				documents,
				urls,
				&recordingPostingReceiver{},
			)
			stop := runEvidenceGroup(t, consumer)
			if got := settleObservation(t, stream.out, batch, nil); got != "ack" {
				stop()
				t.Fatalf("settlement = %q, want ack", got)
			}
			stop()
			if (documents.doc.Headings == nil) == empty ||
				(documents.doc.Outlinks == nil) == empty ||
				(documents.doc.Metadata == nil) == empty || (urls.rows == nil) == empty {
				t.Fatalf("receiver inputs do not preserve %s values: document=%#v metadata=%#v",
					name, documents.doc, urls.rows)
			}
		})
	}
}

func TestIngestURLMetadataPropertiesPreserveNilAndEmpty(t *testing.T) {
	batch := evidenceCarriageBatch(t, "https://example.org/page")
	batch.Metadata = []yagomodel.URIMetadataRow{
		{},
		{Properties: map[string]string{}},
		{Properties: map[string]string{"field": "original"}},
	}
	urls := &evidenceBoundaryURLs{}
	stream := &fakeStream{out: make(chan crawlresults.IngestDelivery)}
	consumer := crawlresults.NewIngestConsumer(
		stream,
		&recordingDocumentReceiver{},
		urls,
		&recordingPostingReceiver{},
	)
	stop := runEvidenceGroup(t, consumer)
	if got := settleObservation(t, stream.out, batch, nil); got != "ack" {
		stop()
		t.Fatalf("settlement = %q, want ack", got)
	}
	stop()
	if len(urls.rows) != 3 || urls.rows[0].Properties != nil ||
		urls.rows[1].Properties == nil || len(urls.rows[1].Properties) != 0 {
		t.Fatalf("metadata properties = %#v, want nil then empty", urls.rows)
	}
	urls.rows[2].Properties["field"] = "changed"
	urls.rows[0].Properties = map[string]string{"field": "changed"}
	if batch.Metadata[2].Properties["field"] != "original" || batch.Metadata[0].Properties != nil {
		t.Fatalf("receiver changed input metadata: %#v", batch.Metadata)
	}
}

type mixedConditionalEvidenceCase struct {
	name        string
	conflict    bool
	recorded    bool
	conditional string
	document    string
}

func TestMixedConditionalEvidenceUsesOriginalIdentities(t *testing.T) {
	for _, test := range []mixedConditionalEvidenceCase{
		{name: "distinct recorded", recorded: true, conditional: "recorded", document: "ack"},
		{name: "distinct refused", conditional: "ack", document: "ack"},
		{name: "same identity", conflict: true, conditional: "nak", document: "nak"},
	} {
		t.Run(test.name, func(t *testing.T) {
			verifyMixedConditionalEvidence(t, test)
		})
	}
}

func verifyMixedConditionalEvidence(t *testing.T, test mixedConditionalEvidenceCase) {
	t.Helper()
	conditional := &scriptedConditionalRecrawl{recorded: test.recorded}
	documents := &recordingDocumentReceiver{}
	urls := &recordingURLReceiver{}
	postings := &recordingPostingReceiver{}
	stream := &fakeStream{out: make(chan crawlresults.IngestDelivery, 2)}
	consumer := crawlresults.NewIngestConsumer(stream, documents, urls, postings)
	consumer.OrderObservations(evidenceCarriageHistory(t))
	consumer.RecordConditionalRecrawl(conditional)
	unchanged := notModifiedBatch("https://example.org/page")
	fallback := evidenceCarriageBatch(t, unchanged.SourceURL)
	fallback.ObservedAt = unchanged.ObservedAt
	if test.conflict {
		fallback.ObservationID = unchanged.ObservationID
	}
	conditionalOutcome := make(chan string, 2)
	documentOutcome := make(chan string, 2)
	stream.out <- settlingDelivery(unchanged, conditionalOutcome)
	stream.out <- settlingDelivery(fallback, documentOutcome)
	stop := runEvidenceGroup(t, consumer)
	gotConditional := awaitSettlement(t, conditionalOutcome)
	gotDocument := awaitSettlement(t, documentOutcome)
	stop()
	if gotConditional != test.conditional || gotDocument != test.document {
		t.Fatalf("settlements = %q/%q, want %q/%q", gotConditional, gotDocument,
			test.conditional, test.document)
	}
	wantCalls := 1
	if test.conflict {
		wantCalls = 0
	}
	if len(conditional.notModifiedURLs) != wantCalls || documents.calls != wantCalls ||
		urls.calls != wantCalls || postings.calls != wantCalls {
		t.Fatalf(
			"effects = conditional:%d document:%d URL:%d posting:%d, want %d each",
			len(
				conditional.notModifiedURLs,
			),
			documents.calls,
			urls.calls,
			postings.calls,
			wantCalls,
		)
	}
	for _, outcome := range []chan string{conditionalOutcome, documentOutcome} {
		select {
		case extra := <-outcome:
			t.Errorf("delivery settled again: %q", extra)
		default:
		}
	}
}

func TestCoalescedFailureSettlesEachDeliveryOnce(t *testing.T) {
	stream := &fakeStream{out: make(chan crawlresults.IngestDelivery, 2)}
	consumer := crawlresults.NewIngestConsumer(stream, &recordingDocumentReceiver{},
		&recordingURLReceiver{err: errors.New("unavailable")}, &recordingPostingReceiver{})
	consumer.OrderObservations(evidenceCarriageHistory(t))
	older := evidenceCarriageBatch(t, "https://example.org/page")
	newer := evidenceCarriageBatch(t, older.SourceURL)
	newer.ObservationID = "newer"
	newer.ObservedAt = older.ObservedAt.Add(time.Second)
	var mu sync.Mutex
	outcomes := make([][]string, 2)
	var settled sync.WaitGroup
	for index, batch := range []yagocrawlcontract.IngestBatch{older, newer} {
		settled.Add(1)
		record := func(outcome string) func(context.Context) error {
			return func(context.Context) error {
				mu.Lock()
				outcomes[index] = append(outcomes[index], outcome)
				mu.Unlock()
				settled.Done()
				return errors.New("settlement failed")
			}
		}
		stream.out <- crawlresults.IngestDelivery{Batch: batch, Ack: record("ack"), Nak: record("nak")}
	}
	drainGroup(consumer, &settled)
	mu.Lock()
	defer mu.Unlock()
	for index, outcome := range outcomes {
		if len(outcome) != 1 || outcome[0] != "nak" {
			t.Errorf("delivery %d settlements = %v, want one nak", index, outcome)
		}
	}
}

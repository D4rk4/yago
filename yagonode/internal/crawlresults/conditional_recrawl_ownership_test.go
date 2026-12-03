package crawlresults_test

import (
	"context"
	"maps"
	"testing"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/crawlresults"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/memvault"
	"github.com/D4rk4/yago/yagonode/internal/rwi"
)

type ownershipPostingReceiver struct {
	postings []yagomodel.RWIPosting
}

func (r *ownershipPostingReceiver) Receive(
	_ context.Context,
	postings []yagomodel.RWIPosting,
) (rwi.Receipt, error) {
	for _, posting := range postings {
		posting.Properties = maps.Clone(posting.Properties)
		r.postings = append(r.postings, posting)
	}

	return rwi.Receipt{}, nil
}

type conditionalAliasRecorder struct {
	calls int
}

func (*conditionalAliasRecorder) RecordResponseValidators(
	context.Context,
	crawlresults.ResponseValidatorObservation,
) error {
	return nil
}

func (r *conditionalAliasRecorder) RecordNotModifiedObservation(
	_ context.Context,
	observation crawlresults.NotModifiedObservation,
) (bool, error) {
	r.calls++
	if observation.ResponseValidators != nil {
		observation.ResponseValidators.ETag = `"changed"`
	}
	observation.Revision.ContentHash = "sha256:changed"

	return true, nil
}

type validatorAliasRecorder struct {
	calls int
}

func (r *validatorAliasRecorder) RecordResponseValidators(
	_ context.Context,
	observation crawlresults.ResponseValidatorObservation,
) error {
	if observation.SourceURL == "https://example.org/first" {
		r.calls++
		if observation.ResponseValidators != nil {
			observation.ResponseValidators.ETag = `"changed"`
		}
	}

	return nil
}

func (*validatorAliasRecorder) RecordNotModifiedObservation(
	context.Context,
	crawlresults.NotModifiedObservation,
) (bool, error) {
	return false, nil
}

type conditionalPointerRecorder struct {
	validators []yagocrawlcontract.HTTPValidators
	revisions  []yagocrawlcontract.DocumentRevision
	responses  []yagocrawlcontract.HTTPValidators
}

func (r *conditionalPointerRecorder) RecordResponseValidators(
	_ context.Context,
	observation crawlresults.ResponseValidatorObservation,
) error {
	r.responses = append(r.responses, *observation.ResponseValidators)
	observation.ResponseValidators.ETag = `"changed"`

	return nil
}

func (r *conditionalPointerRecorder) RecordNotModifiedObservation(
	_ context.Context,
	observation crawlresults.NotModifiedObservation,
) (bool, error) {
	r.validators = append(r.validators, *observation.ResponseValidators)
	r.revisions = append(r.revisions, observation.Revision)
	observation.ResponseValidators.ETag = `"changed"`
	observation.Revision.ContentHash = "sha256:changed"

	return true, nil
}

func TestConditionalRecorderOwnsSharedPointerValues(t *testing.T) {
	stream := &fakeStream{out: make(chan crawlresults.IngestDelivery, 2)}
	consumer := crawlresults.NewIngestConsumer(
		stream, &recordingDocumentReceiver{}, &recordingURLReceiver{}, &ownershipPostingReceiver{},
	)
	consumer.OrderObservations(evidenceCarriageHistory(t))
	recorder := &conditionalPointerRecorder{}
	consumer.RecordConditionalRecrawl(recorder)
	first := notModifiedBatch("https://example.org/first")
	second := notModifiedBatch("https://example.org/second")
	first.ResponseValidators = &yagocrawlcontract.HTTPValidators{ETag: `"original"`}
	second.ResponseValidators = first.ResponseValidators
	second.NotModified = first.NotModified
	originalValidators := *first.ResponseValidators
	originalRevision := first.NotModified.Revision
	outcomes := []chan string{make(chan string, 2), make(chan string, 2)}
	stream.out <- settlingDelivery(first, outcomes[0])
	stream.out <- settlingDelivery(second, outcomes[1])
	stop := runEvidenceGroup(t, consumer)
	for index, outcome := range outcomes {
		if got := awaitSettlement(t, outcome); got != "recorded" {
			stop()
			t.Fatalf("delivery %d settlement = %q, want recorded", index, got)
		}
	}
	stop()
	assertSingleOwnershipSettlement(t, outcomes[0], outcomes[1])
	if len(recorder.validators) != 2 || len(recorder.revisions) != 2 ||
		recorder.validators[0] != originalValidators || recorder.validators[1] != originalValidators ||
		recorder.revisions[0] != originalRevision || recorder.revisions[1] != originalRevision ||
		*first.ResponseValidators != originalValidators || first.NotModified.Revision != originalRevision {
		t.Fatalf(
			"shared values changed: validators=%#v revisions=%#v input=%#v/%#v",
			recorder.validators,
			recorder.revisions,
			*first.ResponseValidators,
			first.NotModified.Revision,
		)
	}
}

func TestResponseValidatorRecorderOwnsSharedPointerValues(t *testing.T) {
	stream := &fakeStream{out: make(chan crawlresults.IngestDelivery, 2)}
	consumer := crawlresults.NewIngestConsumer(
		stream, &recordingDocumentReceiver{}, &recordingURLReceiver{}, &ownershipPostingReceiver{},
	)
	consumer.OrderObservations(evidenceCarriageHistory(t))
	recorder := &conditionalPointerRecorder{}
	consumer.RecordConditionalRecrawl(recorder)
	first := evidenceCarriageBatch(t, "https://example.org/first")
	second := evidenceCarriageBatch(t, "https://example.org/second")
	first.ResponseValidators = &yagocrawlcontract.HTTPValidators{ETag: `"original"`}
	second.ResponseValidators = first.ResponseValidators
	original := *first.ResponseValidators
	outcomes := []chan string{make(chan string, 2), make(chan string, 2)}
	stream.out <- settlingDelivery(first, outcomes[0])
	stream.out <- settlingDelivery(second, outcomes[1])
	stop := runEvidenceGroup(t, consumer)
	for index, outcome := range outcomes {
		if got := awaitSettlement(t, outcome); got != "ack" {
			stop()
			t.Fatalf("delivery %d settlement = %q, want ack", index, got)
		}
	}
	stop()
	assertSingleOwnershipSettlement(t, outcomes[0], outcomes[1])
	if len(recorder.responses) != 2 || recorder.responses[0] != original ||
		recorder.responses[1] != original || *first.ResponseValidators != original {
		t.Fatalf(
			"shared validators changed: observed=%#v input=%#v",
			recorder.responses,
			*first.ResponseValidators,
		)
	}
}

func TestConditionalRecorderCannotChangeAnotherPosting(t *testing.T) {
	for _, test := range []struct {
		name   string
		shared bool
	}{
		{name: "separate"},
		{name: "shared", shared: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			documents := &recordingDocumentReceiver{}
			postings := &ownershipPostingReceiver{}
			stream := &fakeStream{out: make(chan crawlresults.IngestDelivery, 2)}
			consumer := crawlresults.NewIngestConsumer(
				stream,
				documents,
				&recordingURLReceiver{},
				postings,
			)
			consumer.OrderObservations(evidenceCarriageHistory(t))
			recorder := &conditionalAliasRecorder{}
			consumer.RecordConditionalRecrawl(recorder)
			page := evidenceCarriageBatch(t, "https://example.org/page")
			retry := evidenceCarriageBatch(t, page.SourceURL)
			unchanged := notModifiedBatch("https://example.org/conditional")
			unchanged.Document.Metadata = page.Postings[0].Properties
			if !test.shared {
				unchanged.Document.Metadata = maps.Clone(unchanged.Document.Metadata)
			}
			conditionalOutcome := make(chan string, 2)
			pageOutcome := make(chan string, 2)
			stream.out <- settlingDelivery(unchanged, conditionalOutcome)
			stream.out <- settlingDelivery(page, pageOutcome)
			stop := runEvidenceGroup(t, consumer)
			if got := awaitSettlement(t, conditionalOutcome); got != "recorded" {
				stop()
				t.Fatalf("conditional settlement = %q, want recorded", got)
			}
			if got := awaitSettlement(t, pageOutcome); got != "ack" {
				stop()
				t.Fatalf("page settlement = %q, want ack", got)
			}
			originalRetry, changedRetry := assertOwnershipRetries(t, stream.out, retry)
			stop()
			assertSingleOwnershipSettlement(
				t,
				conditionalOutcome,
				pageOutcome,
				originalRetry,
				changedRetry,
			)
			if recorder.calls != 1 || documents.calls != 1 || len(postings.postings) != 1 ||
				postings.postings[0].Properties["field"] != "original" {
				t.Fatalf("conditional calls=%d document calls=%d postings=%#v", recorder.calls,
					documents.calls, postings.postings)
			}
		})
	}
}

func TestUnchangedValidatorCannotChangePendingPosting(t *testing.T) {
	for _, test := range []struct {
		name   string
		shared bool
	}{
		{name: "separate"},
		{name: "shared", shared: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			verifyUnchangedValidatorOwnership(t, test.shared)
		})
	}
}

func verifyUnchangedValidatorOwnership(t *testing.T, shared bool) {
	t.Helper()
	storage, err := memvault.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	_, documents, err := documentstore.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	postings := &ownershipPostingReceiver{}
	stream := &fakeStream{out: make(chan crawlresults.IngestDelivery, 2)}
	consumer := crawlresults.NewIngestConsumer(stream, documents, &recordingURLReceiver{}, postings)
	consumer.OrderObservations(evidenceCarriageHistory(t))
	first := evidenceCarriageBatch(t, "https://example.org/first")
	second := evidenceCarriageBatch(t, "https://example.org/second")
	first.Document.Metadata = maps.Clone(second.Postings[0].Properties)
	prime := make(chan string, 2)
	stream.out <- settlingDelivery(first, prime)
	stop := runEvidenceGroup(t, consumer)
	if got := awaitSettlement(t, prime); got != "ack" {
		stop()
		t.Fatalf("prime settlement = %q, want ack", got)
	}
	stop()
	postings.postings = nil
	first.ObservationID = "first-newer"
	first.ObservedAt = first.ObservedAt.Add(1)
	first.Document.Metadata = second.Postings[0].Properties
	if !shared {
		first.Document.Metadata = maps.Clone(first.Document.Metadata)
	}
	recorder := &validatorAliasRecorder{}
	consumer.RecordConditionalRecrawl(recorder)
	firstOutcome := make(chan string, 2)
	secondOutcome := make(chan string, 2)
	stream.out <- settlingDelivery(first, firstOutcome)
	stream.out <- settlingDelivery(second, secondOutcome)
	stop = runEvidenceGroup(t, consumer)
	if got := awaitSettlement(t, firstOutcome); got != "ack" {
		stop()
		t.Fatalf("unchanged settlement = %q, want ack", got)
	}
	if got := awaitSettlement(t, secondOutcome); got != "ack" {
		stop()
		t.Fatalf("new settlement = %q, want ack", got)
	}
	originalRetry, changedRetry := assertOwnershipRetries(
		t,
		stream.out,
		evidenceCarriageBatch(t, second.SourceURL),
	)
	stop()
	assertSingleOwnershipSettlement(
		t,
		prime,
		firstOutcome,
		secondOutcome,
		originalRetry,
		changedRetry,
	)
	if recorder.calls != 1 || len(postings.postings) != 1 ||
		postings.postings[0].Properties["field"] != "original" {
		t.Fatalf("validator calls=%d postings=%#v", recorder.calls, postings.postings)
	}
}

func assertOwnershipRetries(
	t *testing.T,
	input chan<- crawlresults.IngestDelivery,
	original yagocrawlcontract.IngestBatch,
) (<-chan string, <-chan string) {
	t.Helper()
	originalOutcome := make(chan string, 2)
	input <- settlingDelivery(original, originalOutcome)
	if got := awaitSettlement(t, originalOutcome); got != "ack" {
		t.Fatalf("original retry settlement = %q, want ack", got)
	}
	original.Document.Title = "different"
	changedOutcome := make(chan string, 2)
	input <- settlingDelivery(original, changedOutcome)
	if got := awaitSettlement(t, changedOutcome); got != "nak" {
		t.Fatalf("changed retry settlement = %q, want nak", got)
	}
	return originalOutcome, changedOutcome
}

func assertSingleOwnershipSettlement(t *testing.T, outcomes ...<-chan string) {
	t.Helper()
	for index, outcome := range outcomes {
		select {
		case extra := <-outcome:
			t.Errorf("delivery %d settled again: %q", index, extra)
		default:
		}
	}
}

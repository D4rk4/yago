package crawlresults

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/memvault"
)

type redirectIdentityRun struct {
	consumer  *IngestConsumer
	documents documentstore.DocumentDirectory
	history   *URLObservationHistory
	recorder  *redirectFetchRecorder
	metadata  *countingMetadataReceiver
}

type redirectIdentitySettlement struct {
	acks int
	naks int
}

func newRedirectIdentityRun(t *testing.T) *redirectIdentityRun {
	t.Helper()
	storage, err := memvault.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	documents, receiver, err := documentstore.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	history, err := OpenURLObservationHistory(storage)
	if err != nil {
		t.Fatal(err)
	}
	recorder := &redirectFetchRecorder{}
	metadata := &countingMetadataReceiver{}
	consumer := NewIngestConsumer(nil, receiver, metadata, observationPostingReceiver{})
	consumer.OrderObservations(history)
	consumer.RecordFetches(recorder)
	return &redirectIdentityRun{consumer, documents, history, recorder, metadata}
}

func (s *redirectIdentitySettlement) delivery(batch yagocrawlcontract.IngestBatch) IngestDelivery {
	return IngestDelivery{
		Batch: batch,
		Ack:   func(context.Context) error { s.acks++; return nil },
		Nak:   func(context.Context) error { s.naks++; return nil },
	}
}

func redirectIdentityURL(size int) string {
	const prefix = "https://example.test/"
	return prefix + strings.Repeat("x", size-len(prefix))
}

func redirectIdentityBatch(source, redirect string, at time.Time) yagocrawlcontract.IngestBatch {
	batch := redirectHistoryBatch(redirect, source, "identity", at)
	batch.ProfileHandle = "profile"
	batch.Document.ContentHash = "synthetic"
	batch.Document.ExtractionGeneration = yagocrawlcontract.CurrentExtractionGeneration
	return batch
}

func (r *redirectIdentityRun) requireFetch(t *testing.T, at time.Time, want string) {
	t.Helper()
	if want == "" {
		if len(r.recorder.fetches) != 0 {
			t.Fatalf("unexpected recorded fetches: %+v", r.recorder.fetches)
		}
		return
	}
	if len(r.recorder.fetches) != 1 || r.recorder.fetches[0] != (redirectFetch{
		url: want, profile: "profile", fetched: at,
	}) {
		t.Fatalf("fetches = %+v, want the requested fetch", r.recorder.fetches)
	}
}

func (r *redirectIdentityRun) requireNoDocumentOrHistory(
	t *testing.T,
	batch yagocrawlcontract.IngestBatch,
) {
	t.Helper()
	if _, found, err := r.documents.Document(
		t.Context(),
		batch.Document.NormalizedURL,
	); err != nil ||
		found {
		t.Fatalf("document found = %v, error = %v", found, err)
	}
	for _, url := range []string{batch.SourceURL, batch.RedirectSourceURL} {
		if _, found, err := r.history.readObservation(t.Context(), url); err != nil || found {
			t.Fatalf("observation found = %v, error = %v", found, err)
		}
	}
	if r.metadata.calls != 0 {
		t.Fatalf("metadata deliveries = %d, want none", r.metadata.calls)
	}
}

func TestRedirectSourceIdentityBoundaryAndLegacy(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	target := "https://example.test/target"
	for _, test := range []struct {
		name     string
		source   string
		redirect string
		accept   bool
	}{
		{"at limit", target, redirectIdentityURL(yagomodel.MaximumURLIdentityBytes), true},
		{"trimmed at limit", target, " " + redirectIdentityURL(yagomodel.MaximumURLIdentityBytes) + " ", true},
		{"over limit", target, redirectIdentityURL(yagomodel.MaximumURLIdentityBytes + 1), false},
		{"legacy", target, "", true},
		{"oversized source", redirectIdentityURL(yagomodel.MaximumURLIdentityBytes + 1), "", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			batch := redirectIdentityBatch(test.source, test.redirect, at)
			verifyRedirectIdentityBoundary(t, batch, test.accept)
		})
	}
}

func verifyRedirectIdentityBoundary(
	t *testing.T,
	batch yagocrawlcontract.IngestBatch,
	accept bool,
) {
	t.Helper()
	run := newRedirectIdentityRun(t)
	settlement := &redirectIdentitySettlement{}
	run.consumer.absorb(t.Context(), settlement.delivery(batch))
	if !accept {
		if settlement.acks != 0 || settlement.naks != 1 {
			t.Fatalf("refusal settlement = %+v, want redelivery", settlement)
		}
		run.requireNoDocumentOrHistory(t, batch)
		run.requireFetch(t, batch.Document.FetchedAt, "")
		return
	}
	if settlement.acks != 1 || settlement.naks != 0 {
		t.Fatalf("acceptance settlement = %+v, want acknowledgement", settlement)
	}
	if _, found, err := run.documents.Document(
		t.Context(),
		batch.Document.NormalizedURL,
	); err != nil ||
		!found {
		t.Fatalf("document found = %v, error = %v", found, err)
	}
	want := batch.SourceURL
	if batch.RedirectSourceURL != "" {
		want = batch.RedirectSourceURL
	}
	run.requireFetch(t, batch.Document.FetchedAt, want)
}

type redirectIdentityBindingRecorder struct {
	calls int
	bound bool
}

func (r *redirectIdentityBindingRecorder) RecordResponseValidators(
	_ context.Context,
	_ ResponseValidatorObservation,
) error {
	r.calls++
	r.bound = false
	return nil
}

func (*redirectIdentityBindingRecorder) RecordNotModifiedObservation(
	context.Context,
	NotModifiedObservation,
) (bool, error) {
	return false, nil
}

func TestOversizedRedirectSourceDoesNotChangeScheduleOnlyState(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	run := newRedirectIdentityRun(t)
	batch := redirectIdentityBatch(
		"https://example.test/target",
		redirectIdentityURL(yagomodel.MaximumURLIdentityBytes+1),
		at,
	)
	newer := redirectIdentityBatch(batch.SourceURL, "", at.Add(time.Minute))
	newer.ObservationID = "newer"
	if err := run.history.Complete(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{newer},
	); err != nil {
		t.Fatal(err)
	}
	before, _, err := run.history.readObservation(t.Context(), batch.SourceURL)
	if err != nil {
		t.Fatal(err)
	}
	binding := &redirectIdentityBindingRecorder{bound: true}
	run.consumer.RecordConditionalRecrawl(binding)
	settlement := &redirectIdentitySettlement{}
	run.consumer.absorb(t.Context(), settlement.delivery(batch))
	if settlement.acks != 0 || settlement.naks != 1 {
		t.Fatalf("settlement = %+v, want redelivery", settlement)
	}
	if _, found, err := run.documents.Document(t.Context(), batch.SourceURL); err != nil || found {
		t.Fatalf("document found = %v, error = %v", found, err)
	}
	after, found, err := run.history.readObservation(t.Context(), batch.SourceURL)
	if err != nil || !found || !reflect.DeepEqual(before, after) {
		t.Fatalf("target observation changed: %+v, found = %v, error = %v", after, found, err)
	}
	if _, found, err := run.history.readObservation(
		t.Context(),
		batch.RedirectSourceURL,
	); err != nil ||
		found {
		t.Fatalf("source observation found = %v, error = %v", found, err)
	}
	if binding.calls != 0 || !binding.bound {
		t.Fatalf("binding = %+v, want the original binding unchanged", binding)
	}
	run.requireFetch(t, at, "")
}

func TestGroupedOversizedRedirectDoesNotAffectValidDelivery(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	run := newRedirectIdentityRun(t)
	invalid := redirectIdentityBatch(
		"https://example.test/invalid-target",
		redirectIdentityURL(yagomodel.MaximumURLIdentityBytes+1),
		at,
	)
	valid := redirectIdentityBatch(
		"https://example.test/valid-target",
		"https://example.test/valid-source",
		at,
	)
	valid.ObservationID = "valid"
	invalidSettlement, validSettlement := &redirectIdentitySettlement{}, &redirectIdentitySettlement{}
	run.consumer.absorbGroup(
		t.Context(),
		[]IngestDelivery{invalidSettlement.delivery(invalid), validSettlement.delivery(valid)},
	)
	if invalidSettlement.acks != 0 || invalidSettlement.naks != 1 || validSettlement.acks != 1 ||
		validSettlement.naks != 0 {
		t.Fatalf(
			"invalid settlement = %+v, valid settlement = %+v",
			invalidSettlement,
			validSettlement,
		)
	}
	if _, found, err := run.documents.Document(
		t.Context(),
		invalid.SourceURL,
	); err != nil ||
		found {
		t.Fatalf("invalid document found = %v, error = %v", found, err)
	}
	if _, found, err := run.documents.Document(t.Context(), valid.SourceURL); err != nil || !found {
		t.Fatalf("valid document found = %v, error = %v", found, err)
	}
	for _, url := range []string{invalid.SourceURL, invalid.RedirectSourceURL} {
		if _, found, err := run.history.readObservation(t.Context(), url); err != nil || found {
			t.Fatalf("invalid observation found = %v, error = %v", found, err)
		}
	}
	run.requireFetch(t, at, valid.RedirectSourceURL)
}

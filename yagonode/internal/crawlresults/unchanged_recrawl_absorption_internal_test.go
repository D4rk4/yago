package crawlresults

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/memvault"
	"github.com/D4rk4/yago/yagonode/internal/urlmeta"
)

type scriptedAbsorbedRevisionHistory struct {
	revisions   []*yagocrawlcontract.DocumentRevision
	readErr     error
	completeErr error
	completed   []*yagocrawlcontract.DocumentRevision
}

func (h *scriptedAbsorbedRevisionHistory) Begin(
	context.Context,
	[]yagocrawlcontract.IngestBatch,
) ([]observationDisposition, error) {
	return nil, nil
}

func (h *scriptedAbsorbedRevisionHistory) Complete(
	context.Context,
	[]yagocrawlcontract.IngestBatch,
) error {
	return errors.New("completed without an absorbed revision")
}

func (h *scriptedAbsorbedRevisionHistory) AbsorbedRevisions(
	context.Context,
	[]yagocrawlcontract.IngestBatch,
) ([]*yagocrawlcontract.DocumentRevision, error) {
	return h.revisions, h.readErr
}

func (h *scriptedAbsorbedRevisionHistory) CompleteAbsorbed(
	_ context.Context,
	_ []yagocrawlcontract.IngestBatch,
	revisions []*yagocrawlcontract.DocumentRevision,
) error {
	if h.completeErr != nil {
		return h.completeErr
	}
	h.completed = revisions

	return nil
}

type countingMetadataReceiver struct {
	calls int
}

func (r *countingMetadataReceiver) Receive(
	context.Context,
	[]yagomodel.URIMetadataRow,
) (urlmeta.Receipt, error) {
	r.calls++

	return urlmeta.Receipt{}, nil
}

type revisionComparisonRun struct {
	consumer *IngestConsumer
	history  *scriptedAbsorbedRevisionHistory
	metadata *countingMetadataReceiver
	acks     int
	naks     int
}

func newRevisionComparisonRun(
	t *testing.T,
	wrap func(documentstore.DocumentReceiver) documentstore.DocumentReceiver,
) *revisionComparisonRun {
	t.Helper()
	storage, err := memvault.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	_, receiver, err := documentstore.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	run := &revisionComparisonRun{
		history:  &scriptedAbsorbedRevisionHistory{},
		metadata: &countingMetadataReceiver{},
	}
	run.consumer = NewIngestConsumer(
		nil,
		wrap(receiver),
		run.metadata,
		observationPostingReceiver{},
	)
	run.consumer.observations = run.history

	return run
}

func comparingDocuments(receiver documentstore.DocumentReceiver) documentstore.DocumentReceiver {
	return receiver
}

func (r *revisionComparisonRun) absorb(t *testing.T, title string, fetchedAt time.Time) {
	t.Helper()
	r.absorbWithProfile(t, title, fetchedAt, nil)
}

func (r *revisionComparisonRun) absorbWithProfile(
	t *testing.T,
	title string,
	fetchedAt time.Time,
	profile *yagocrawlcontract.CrawlProfile,
) {
	t.Helper()
	const page = "https://example.org/harbor"
	batch := yagocrawlcontract.IngestBatch{
		SourceURL:     page,
		ObservationID: fetchedAt.Format(time.RFC3339Nano),
		ObservedAt:    fetchedAt,
	}
	if profile != nil {
		batch.ProfileHandle = profile.Handle
	}
	if title != "" {
		batch.Document = yagocrawlcontract.DocumentIngest{
			NormalizedURL:        page,
			Title:                title,
			ExtractedText:        "Departures every hour",
			ContentHash:          "hash-" + title,
			ExtractionGeneration: 2,
			FetchedAt:            fetchedAt,
			IndexedAt:            fetchedAt,
		}
	}
	r.consumer.absorb(t.Context(), IngestDelivery{
		Batch:        batch,
		CrawlProfile: profile,
		Ack:          func(context.Context) error { r.acks++; return nil },
		Nak:          func(context.Context) error { r.naks++; return nil },
	})
}

func (r *revisionComparisonRun) requireCompleted(
	t *testing.T,
	want *yagocrawlcontract.DocumentRevision,
) {
	t.Helper()
	if len(r.history.completed) != 1 {
		t.Fatalf("completed revisions = %d, want one", len(r.history.completed))
	}
	got := r.history.completed[0]
	if want == nil {
		if got != nil {
			t.Fatalf("completed revision = %+v, want none", *got)
		}

		return
	}
	if got == nil || !got.Matches(*want) {
		t.Fatalf("completed revision = %+v, want %+v", got, *want)
	}
}

func harborRevision(title string, fetchedAt time.Time) *yagocrawlcontract.DocumentRevision {
	return &yagocrawlcontract.DocumentRevision{
		ContentHash:          "hash-" + title,
		ExtractionGeneration: 2,
		FetchedAt:            fetchedAt,
	}
}

func TestIngestCompletionRecordsTheRevisionTheStoreHolds(t *testing.T) {
	run := newRevisionComparisonRun(t, comparingDocuments)
	first := absorbedRevisionFirstFetch
	run.history.revisions = []*yagocrawlcontract.DocumentRevision{nil}

	run.absorb(t, "timetable", first)
	run.requireCompleted(t, harborRevision("timetable", first))

	run.absorb(t, "timetable", first.Add(24*time.Hour))
	run.requireCompleted(t, harborRevision("timetable", first))

	run.absorb(t, "closure", first.Add(48*time.Hour))
	run.requireCompleted(t, harborRevision("closure", first.Add(48*time.Hour)))

	run.absorb(t, "", first.Add(72*time.Hour))
	run.requireCompleted(t, nil)
	if run.acks != 4 || run.naks != 0 || run.metadata.calls != 4 {
		t.Fatalf("acks=%d naks=%d metadata deliveries=%d, want 4, 0, 4",
			run.acks, run.naks, run.metadata.calls)
	}
}

func TestUnchangedRecrawlNeedsAnAbsorbedRevisionThatMatchesTheStoredRevision(t *testing.T) {
	first := absorbedRevisionFirstFetch
	for _, tc := range []struct {
		name         string
		absorbed     *yagocrawlcontract.DocumentRevision
		wantMetadata int
	}{
		{name: "matching revision", absorbed: harborRevision("timetable", first), wantMetadata: 1},
		{name: "no revision", wantMetadata: 2},
		{
			name:         "other fetch of the same content",
			absorbed:     harborRevision("timetable", first.Add(time.Hour)),
			wantMetadata: 2,
		},
		{
			name:         "other content",
			absorbed:     harborRevision("closure", first),
			wantMetadata: 2,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := newRevisionComparisonRun(t, comparingDocuments)
			run.history.revisions = []*yagocrawlcontract.DocumentRevision{nil}
			run.absorb(t, "timetable", first)
			run.history.revisions = []*yagocrawlcontract.DocumentRevision{tc.absorbed}

			run.absorb(t, "timetable", first.Add(24*time.Hour))

			if run.acks != 2 || run.metadata.calls != tc.wantMetadata {
				t.Fatalf("acks=%d metadata deliveries=%d, want 2 and %d",
					run.acks, run.metadata.calls, tc.wantMetadata)
			}
			run.requireCompleted(t, harborRevision("timetable", first))
		})
	}
}

func TestRecrawlIsRedeliveredWhenTheAbsorbedRevisionCannotBeRead(t *testing.T) {
	run := newRevisionComparisonRun(t, comparingDocuments)
	run.history.readErr = errors.New("history read failed")

	run.absorb(t, "timetable", absorbedRevisionFirstFetch)

	if run.acks != 0 || run.naks != 1 || run.metadata.calls != 0 {
		t.Fatalf("acks=%d naks=%d metadata deliveries=%d, want 0, 1, 0",
			run.acks, run.naks, run.metadata.calls)
	}
	run.history.readErr = nil
	run.history.revisions = []*yagocrawlcontract.DocumentRevision{nil}

	run.absorb(t, "timetable", absorbedRevisionFirstFetch)

	if run.acks != 1 || run.naks != 1 {
		t.Fatalf("readable history: acks=%d naks=%d, want 1 and 1", run.acks, run.naks)
	}
}

func TestUnchangedRecrawlIsRedeliveredWhenItsObservationCannotBeCompleted(t *testing.T) {
	run := newRevisionComparisonRun(t, comparingDocuments)
	first := absorbedRevisionFirstFetch
	run.history.revisions = []*yagocrawlcontract.DocumentRevision{nil}
	run.absorb(t, "timetable", first)
	run.history.revisions = []*yagocrawlcontract.DocumentRevision{
		harborRevision("timetable", first),
	}
	run.history.completeErr = errors.New("history write failed")

	run.absorb(t, "timetable", first.Add(24*time.Hour))

	if run.acks != 1 || run.naks != 1 || run.metadata.calls != 1 {
		t.Fatalf("acks=%d naks=%d metadata deliveries=%d, want 1, 1, 1",
			run.acks, run.naks, run.metadata.calls)
	}
	run.history.completeErr = nil

	run.absorb(t, "timetable", first.Add(24*time.Hour))

	if run.acks != 2 || run.naks != 1 || run.metadata.calls != 1 {
		t.Fatalf("writable history: acks=%d naks=%d metadata deliveries=%d, want 2, 1, 1",
			run.acks, run.naks, run.metadata.calls)
	}
}

type unreservedRevisionComparison struct {
	documentstore.DocumentReceiver
	comparisons *int
}

func (u unreservedRevisionComparison) SubmittedReservedRevisions(
	context.Context,
	documentstore.DocumentLineageReservation,
	[]documentstore.Document,
) ([]documentstore.SubmittedRevision, error) {
	*u.comparisons++

	return nil, errors.New("compared without a lineage reservation")
}

func TestRecrawlWithoutALineageReservationTakesTheFullIngest(t *testing.T) {
	comparisons := 0
	run := newRevisionComparisonRun(
		t,
		func(receiver documentstore.DocumentReceiver) documentstore.DocumentReceiver {
			return unreservedRevisionComparison{
				DocumentReceiver: documentReceiverWithoutCapabilities{receiver},
				comparisons:      &comparisons,
			}
		},
	)

	run.absorb(t, "timetable", absorbedRevisionFirstFetch)
	run.absorb(t, "timetable", absorbedRevisionFirstFetch.Add(24*time.Hour))

	if comparisons != 0 || run.acks != 2 || run.metadata.calls != 2 {
		t.Fatalf("comparisons=%d acks=%d metadata deliveries=%d, want 0, 2, 2",
			comparisons, run.acks, run.metadata.calls)
	}
}

type documentReceiverWithoutCapabilities struct {
	documentstore.DocumentReceiver
}

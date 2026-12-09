package crawlresults

import (
	"errors"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
)

var absorbedRevisionFirstFetch = time.Date(2026, 9, 1, 8, 0, 0, 0, time.UTC)

func absorbedTestRevision(fetchedAt time.Time) *yagocrawlcontract.DocumentRevision {
	return &yagocrawlcontract.DocumentRevision{
		ContentHash:          "hash-page",
		ExtractionGeneration: 2,
		FetchedAt:            fetchedAt,
	}
}

func requireAbsorbedRevision(
	t *testing.T,
	history *URLObservationHistory,
	batch yagocrawlcontract.IngestBatch,
	want *yagocrawlcontract.DocumentRevision,
) {
	t.Helper()
	revisions, err := history.AbsorbedRevisions(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{batch},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(revisions) != 1 {
		t.Fatalf("absorbed revisions = %d, want one for the batch", len(revisions))
	}
	got := revisions[0]
	if want == nil {
		if got != nil {
			t.Fatalf("absorbed revision = %+v, want none", *got)
		}

		return
	}
	if got == nil || !got.Matches(*want) {
		t.Fatalf("absorbed revision = %+v, want %+v", got, *want)
	}
}

func TestAbsorbedRevisionFollowsTheLatestCompletedObservation(t *testing.T) {
	history, engine := openObservationFaultHistory(t)
	first := historyBatch("first", absorbedRevisionFirstFetch)
	revision := absorbedTestRevision(absorbedRevisionFirstFetch)
	requireAbsorbedRevision(t, history, first, nil)

	if err := history.CompleteAbsorbed(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{first},
		[]*yagocrawlcontract.DocumentRevision{revision},
	); err != nil {
		t.Fatal(err)
	}
	requireAbsorbedRevision(t, history, first, revision)
	elsewhere := historyBatch("first", absorbedRevisionFirstFetch)
	elsewhere.SourceURL = "https://example.org/elsewhere"
	requireAbsorbedRevision(t, history, elsewhere, nil)

	recrawl := historyBatch("recrawl", absorbedRevisionFirstFetch.Add(24*time.Hour))
	if err := history.CompleteAbsorbed(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{recrawl},
		[]*yagocrawlcontract.DocumentRevision{revision},
	); err != nil {
		t.Fatal(err)
	}
	requireAbsorbedRevision(t, history, recrawl, revision)
	if err := history.CompleteAbsorbed(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{first},
		[]*yagocrawlcontract.DocumentRevision{absorbedTestRevision(time.Time{})},
	); err == nil {
		t.Fatal("superseded observation replaced the absorbed revision")
	}
	requireAbsorbedRevision(t, history, recrawl, revision)

	removal := historyBatch("removal", absorbedRevisionFirstFetch.Add(48*time.Hour))
	if err := history.Complete(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{removal},
	); err != nil {
		t.Fatal(err)
	}
	requireAbsorbedRevision(t, history, removal, nil)

	engine.buckets[urlObservationBucket][string(observationURLKey(first.SourceURL))] = []byte(
		`{"ObservedAt":"2026-09-01T08:00:00Z","ObservationID":"first"}`,
	)
	requireAbsorbedRevision(t, history, first, nil)
}

func TestAbsorbedRevisionsReportHistoryReadFailures(t *testing.T) {
	history, engine := openObservationFaultHistory(t)
	batch := historyBatch("first", absorbedRevisionFirstFetch)
	batches := []yagocrawlcontract.IngestBatch{batch}
	engine.buckets[urlObservationBucket][string(observationURLKey(batch.SourceURL))] = []byte("{")
	if _, err := history.AbsorbedRevisions(t.Context(), batches); err == nil {
		t.Fatal("malformed observation record was read as an absorbed revision")
	}
	delete(engine.buckets[urlObservationBucket], string(observationURLKey(batch.SourceURL)))
	if _, err := history.AbsorbedRevisions(t.Context(), batches); err != nil {
		t.Fatalf("readable history was refused: %v", err)
	}
	engine.viewErr = errors.New("view failed")
	if _, err := history.AbsorbedRevisions(t.Context(), batches); !errors.Is(err, engine.viewErr) {
		t.Fatalf("view failure = %v", err)
	}
}

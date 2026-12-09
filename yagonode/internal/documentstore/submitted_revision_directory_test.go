package documentstore

import (
	"errors"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

var (
	submittedRevisionFirstFetch  = time.Date(2026, 9, 1, 8, 0, 0, 0, time.UTC)
	submittedRevisionSecondFetch = submittedRevisionFirstFetch.Add(24 * time.Hour)
)

func submittedRevisionDocument(normalizedURL string, contentHash string) Document {
	return Document{
		NormalizedURL:        normalizedURL,
		Title:                "Timetable",
		ExtractedText:        "Departures every hour",
		ContentHash:          contentHash,
		ExtractionGeneration: 2,
		ClusterID:            "cluster-" + contentHash,
		RepresentativeURL:    normalizedURL,
		FetchedAt:            submittedRevisionFirstFetch,
		IndexedAt:            submittedRevisionFirstFetch,
	}
}

func refetchedSubmission(stored Document) Document {
	stored.ClusterID = ""
	stored.RepresentativeURL = ""
	stored.FetchedAt = submittedRevisionSecondFetch
	stored.IndexedAt = submittedRevisionSecondFetch

	return stored
}

func requireSubmittedRevision(
	t *testing.T,
	name string,
	got SubmittedRevision,
	want SubmittedRevision,
) {
	t.Helper()
	if got.StoredContentHash != want.StoredContentHash ||
		got.StoredExtractionGeneration != want.StoredExtractionGeneration ||
		!got.StoredFetchedAt.Equal(want.StoredFetchedAt) ||
		got.Stored != want.Stored ||
		got.Unchanged != want.Unchanged {
		t.Fatalf("%s revision = %+v, want %+v", name, got, want)
	}
}

func TestSubmittedReservedRevisionsCompareEachSubmissionWithItsStoredRevision(t *testing.T) {
	_, receiver := openDocuments(t)
	documents := receiver.(documentVault)
	harbor := submittedRevisionDocument("https://example.org/harbor", "hash-harbor")
	pier := submittedRevisionDocument("https://example.org/pier", "hash-pier")
	quay := submittedRevisionDocument("https://example.org/quay", "hash-quay")
	if _, err := receiver.Receive(t.Context(), []Document{harbor, pier}); err != nil {
		t.Fatal(err)
	}
	reservation, err := documents.ReserveDocumentLineages(
		t.Context(),
		[]string{harbor.NormalizedURL, pier.NormalizedURL, quay.NormalizedURL},
	)
	if err != nil {
		t.Fatal(err)
	}
	defer documents.ReleaseDocumentLineages(reservation)
	retitled := refetchedSubmission(pier)
	retitled.Title = "Pier closed"

	revisions, err := documents.SubmittedReservedRevisions(
		t.Context(),
		reservation,
		[]Document{refetchedSubmission(harbor), retitled, refetchedSubmission(quay), {}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(revisions) != 4 {
		t.Fatalf("revisions = %d, want one for each submission", len(revisions))
	}
	requireSubmittedRevision(t, "unchanged", revisions[0], SubmittedRevision{
		StoredContentHash:          "hash-harbor",
		StoredExtractionGeneration: 2,
		StoredFetchedAt:            submittedRevisionFirstFetch,
		Stored:                     true,
		Unchanged:                  true,
	})
	requireSubmittedRevision(t, "changed", revisions[1], SubmittedRevision{
		StoredContentHash:          "hash-pier",
		StoredExtractionGeneration: 2,
		StoredFetchedAt:            submittedRevisionFirstFetch,
		Stored:                     true,
	})
	requireSubmittedRevision(t, "first", revisions[2], SubmittedRevision{})
	requireSubmittedRevision(t, "without URL", revisions[3], SubmittedRevision{})
}

func TestSubmittedReservedRevisionsRefuseAReservationThatDoesNotCoverTheSubmission(t *testing.T) {
	_, firstReceiver := openDocuments(t)
	_, secondReceiver := openDocuments(t)
	first := firstReceiver.(documentVault)
	second := secondReceiver.(documentVault)
	source := "https://example.org/harbor"
	reservation, err := first.ReserveDocumentLineages(t.Context(), []string{source})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.SubmittedReservedRevisions(
		t.Context(),
		reservation,
		[]Document{{NormalizedURL: source}},
	); err != nil {
		t.Fatalf("covering reservation was refused: %v", err)
	}
	for _, test := range []struct {
		name        string
		documents   documentVault
		reservation DocumentLineageReservation
		url         string
	}{
		{name: "nil reservation", documents: first, url: source},
		{name: "wrong owner", documents: second, reservation: reservation, url: source},
		{
			name:        "uncovered source",
			documents:   first,
			reservation: reservation,
			url:         "https://example.org/pier",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := test.documents.SubmittedReservedRevisions(
				t.Context(),
				test.reservation,
				[]Document{{NormalizedURL: test.url}},
			); err == nil {
				t.Fatal("invalid reservation was accepted")
			}
		})
	}
	first.ReleaseDocumentLineages(reservation)
	if _, err := first.SubmittedReservedRevisions(
		t.Context(),
		reservation,
		[]Document{{NormalizedURL: source}},
	); err == nil {
		t.Fatal("released reservation was accepted")
	}
}

func TestSubmittedReservedRevisionsReportStoredRevisionReadFailures(t *testing.T) {
	_, documents, engine := openDocumentStorageFaultVault(t)
	harbor := submittedRevisionDocument("https://example.org/harbor", "hash-harbor")
	if _, err := documents.Receive(t.Context(), []Document{harbor}); err != nil {
		t.Fatal(err)
	}
	reservation, err := documents.ReserveDocumentLineages(
		t.Context(),
		[]string{harbor.NormalizedURL},
	)
	if err != nil {
		t.Fatal(err)
	}
	defer documents.ReleaseDocumentLineages(reservation)
	submissions := []Document{refetchedSubmission(harbor)}
	anchorFailure := errors.New("inbound anchor read")
	engine.readErrors[inboundAnchorBucket] = anchorFailure
	if _, err := documents.SubmittedReservedRevisions(
		t.Context(),
		reservation,
		submissions,
	); !errors.Is(err, anchorFailure) {
		t.Fatalf("inbound anchor failure = %v", err)
	}
	delete(engine.readErrors, inboundAnchorBucket)
	revisions, err := documents.SubmittedReservedRevisions(t.Context(), reservation, submissions)
	if err != nil || !revisions[0].Unchanged {
		t.Fatalf("readable revision = %+v, %v", revisions, err)
	}
	engine.putRaw(documentLocationBucketName, vault.Key(harbor.NormalizedURL), []byte{1})
	if _, err := documents.SubmittedReservedRevisions(
		t.Context(),
		reservation,
		submissions,
	); err == nil {
		t.Fatal("malformed stored document location was accepted")
	}
}

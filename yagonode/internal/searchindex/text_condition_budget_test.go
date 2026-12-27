package searchindex

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

type deadlineDocumentDirectory struct {
	*fakeDocumentDirectory
	loads int
}

func (directory *deadlineDocumentDirectory) Document(
	ctx context.Context,
	id string,
) (documentstore.Document, bool, error) {
	directory.loads++
	if directory.loads == 2 {
		<-ctx.Done()
		return documentstore.Document{}, false, fmt.Errorf("load document: %w", ctx.Err())
	}
	return directory.fakeDocumentDirectory.Document(ctx, id)
}

func TestTextConditionDeadlineRetainsRowsForEvidence(t *testing.T) {
	documents := []documentstore.Document{
		{
			NormalizedURL: "https://example.test/one",
			Title:         "amber lantern",
			ExtractedText: "amber lantern",
		},
		{
			NormalizedURL: "https://example.test/two",
			Title:         "amber lantern",
			ExtractedText: "amber lantern",
		},
	}
	directory := &deadlineDocumentDirectory{
		fakeDocumentDirectory: newFakeDocumentDirectory(documents...),
	}
	index, err := NewBleveDiskIndex(
		t.Context(),
		filepath.Join(t.TempDir(), "search.bleve"),
		directory,
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	if err := index.IndexBatch(t.Context(), documents); err != nil {
		t.Fatal(err)
	}
	request := SearchRequest{
		Query: "amber lantern", Terms: []string{"amber", "lantern"},
		RequiredPhrases: []string{"amber lantern"}, MaxResults: 2, CandidateOnly: true,
	}
	ctx, cancel := context.WithTimeout(t.Context(), 800*time.Millisecond)
	defer cancel()
	partial, _, err := index.searchTextConditionHitsWithin(ctx, request, len(documents), 10)
	if err != nil || !partial.Partial || !partial.TotalLowerBound || len(partial.Results) != 1 {
		t.Fatalf(
			"rows=%d partial=%t lower=%t error=%v",
			len(partial.Results),
			partial.Partial,
			partial.TotalLowerBound,
			err,
		)
	}
	evidence, err := index.SearchEvidence(ctx, request, partial.Results)
	if err != nil || ctx.Err() != nil || len(evidence) != 1 {
		t.Fatalf("evidence=%d context=%v error=%v", len(evidence), ctx.Err(), err)
	}
}

func TestTextConditionBudgetReservesCallerTime(t *testing.T) {
	now := time.Now()
	if got := textConditionScanBudget(t.Context(), now); got != completeDiskSearchMaximumDuration {
		t.Fatalf("no deadline budget = %v", got)
	}
	short, cancelShort := context.WithDeadline(t.Context(), now.Add(4*time.Second))
	defer cancelShort()
	if got := textConditionScanBudget(short, now); got != 3*time.Second {
		t.Fatalf("short deadline budget = %v", got)
	}
	long, cancelLong := context.WithDeadline(t.Context(), now.Add(12*time.Second))
	defer cancelLong()
	if got := textConditionScanBudget(long, now); got != completeDiskSearchMaximumDuration {
		t.Fatalf("long deadline budget = %v", got)
	}
}

func TestTextConditionStorageErrorRemainsAnError(t *testing.T) {
	doc := documentstore.Document{NormalizedURL: "https://example.test/one", Title: "amber lantern"}
	directory := newFakeDocumentDirectory(doc)
	index, err := NewBleveDiskIndex(
		t.Context(),
		filepath.Join(t.TempDir(), "search.bleve"),
		directory,
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	if err := index.Index(t.Context(), doc); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("document read failed")
	directory.err = failure
	request := SearchRequest{
		Query: "amber lantern", Terms: []string{"amber", "lantern"},
		RequiredPhrases: []string{"amber lantern"}, MaxResults: 1,
	}
	_, _, err = index.searchTextConditionHitsWithin(t.Context(), request, 1, 10)
	if !errors.Is(err, failure) {
		t.Fatalf("error = %v, want storage failure", err)
	}
}

func TestTextConditionCancellationRemainsAnError(t *testing.T) {
	doc := documentstore.Document{NormalizedURL: "https://example.test/one", Title: "amber lantern"}
	directory := newFakeDocumentDirectory(doc)
	index, err := NewBleveDiskIndex(
		t.Context(),
		filepath.Join(t.TempDir(), "search.bleve"),
		directory,
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	if err := index.Index(t.Context(), doc); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, _, err = index.searchTextConditionHitsWithin(
		ctx,
		SearchRequest{RequiredPhrases: []string{"amber lantern"}, MaxResults: 1},
		1,
		10,
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want cancellation", err)
	}
}

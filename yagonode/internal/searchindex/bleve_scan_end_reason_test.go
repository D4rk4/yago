package searchindex

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/blevesearch/bleve/v2/search"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

type scanEndingDirectory struct {
	*fakeDocumentDirectory
	stop    context.CancelCauseFunc
	failure error
}

func (d scanEndingDirectory) Document(
	ctx context.Context,
	_ string,
) (documentstore.Document, bool, error) {
	d.stop(ErrCompleteSearchBudgetExceeded)
	if d.failure != nil {
		return documentstore.Document{}, false, d.failure
	}

	return documentstore.Document{}, false, fmt.Errorf("read transaction: %w", ctx.Err())
}

func TestTextConditionScanReportsStorageFailureAfterItsTimeLimit(t *testing.T) {
	failure := errors.New("synthetic storage failure")
	for _, tc := range []struct {
		name    string
		failure error
	}{
		{"time limit", nil},
		{"storage failure", failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, stop := context.WithCancelCause(t.Context())
			index := &BleveDiskIndex{documents: scanEndingDirectory{
				fakeDocumentDirectory: newFakeDocumentDirectory(),
				stop:                  stop,
				failure:               tc.failure,
			}}
			scan := textConditionScan{facets: newFacetCollector(false)}
			err := index.collectTextConditionPage(
				ctx, SearchRequest{MaxResults: 1},
				completeSearchPageProbeResult(
					search.DocumentMatchCollection{{ID: "https://example.test/one"}},
				),
				&scan, true,
			)
			set := scan.result(1)
			if !errors.Is(err, tc.failure) || set.OutOfTime != (tc.failure == nil) ||
				set.Partial != (tc.failure == nil) {
				t.Fatalf("set = %+v, error = %v", set, err)
			}
		})
	}
}

func TestBoundedScanSeparatesItsHitWindowFromItsTimeLimit(t *testing.T) {
	documents := make([]documentstore.Document, 0, 5)
	for number := range 5 {
		documents = append(documents, documentstore.Document{
			NormalizedURL: fmt.Sprintf("https://example.test/%d", number),
			Title:         "amber lantern",
			ExtractedText: "amber lantern",
		})
	}
	index, err := NewBleveDiskIndex(
		t.Context(), filepath.Join(t.TempDir(), "index.bleve"),
		newFakeDocumentDirectory(documents...), nil,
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
		RequiredPhrases: []string{"amber lantern"}, MaxResults: 4, CandidateOnly: true,
	}
	for _, tc := range []struct {
		window  int
		partial bool
	}{{2, true}, {10, false}} {
		set, _, err := index.searchBoundedHitsWithin(
			t.Context(), request, len(documents), tc.window,
		)
		if err != nil || set.Partial != tc.partial || set.OutOfTime {
			t.Fatalf("window = %d, set = %+v, error = %v", tc.window, set, err)
		}
	}
}

func TestSecondScanKeepsItsEndReasonWithTheFirstRows(t *testing.T) {
	for _, tc := range []struct {
		name      string
		outOfTime bool
	}{
		{"time limit", true},
		{"hit window", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			index, probe, _ := largeSearchFixture(t)
			index.documents = newFakeDocumentDirectory()
			probe.secondPage.Total++
			ctx, stop := context.WithCancelCause(t.Context())
			defer stop(nil)
			if tc.outOfTime {
				index.documents = scanEndingDirectory{
					fakeDocumentDirectory: newFakeDocumentDirectory(), stop: stop,
				}
			}
			scan, err := index.scanTextConditionSecondSnapshot(
				ctx, SearchRequest{MaxResults: 2}, 1000, len(probe.secondPage.Hits),
				textConditionScan{results: []SearchResult{{URL: "https://example.test/first"}}},
			)
			set := scan.result(2)
			if err != nil || len(set.Results) != 1 || !set.Partial ||
				set.OutOfTime != tc.outOfTime {
				t.Fatalf("set = %+v, error = %v", set, err)
			}
		})
	}
}

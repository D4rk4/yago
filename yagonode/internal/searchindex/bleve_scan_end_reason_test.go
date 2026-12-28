package searchindex

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blevesearch/bleve/v2/search"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

type scanEndingDirectory struct {
	*fakeDocumentDirectory
	failure error
}

func (d scanEndingDirectory) Document(
	ctx context.Context,
	_ string,
) (documentstore.Document, bool, error) {
	<-ctx.Done()
	if d.failure != nil {
		return documentstore.Document{}, false, d.failure
	}

	return documentstore.Document{}, false, fmt.Errorf("read transaction: %w", ctx.Err())
}

func timeLimitedScanContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeoutCause(
		t.Context(), time.Second, ErrCompleteSearchBudgetExceeded,
	)
	t.Cleanup(cancel)

	return ctx
}

func TestTextConditionScanReportsStorageFailureAfterItsTimeLimit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		failure error
	}{
		{"time limit", nil},
		{"storage failure", errors.New("synthetic storage failure")},
		{"canceled storage operation", fmt.Errorf("synthetic lease: %w", context.Canceled)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				index := &BleveDiskIndex{documents: scanEndingDirectory{
					fakeDocumentDirectory: newFakeDocumentDirectory(),
					failure:               tc.failure,
				}}
				scan := textConditionScan{facets: newFacetCollector(false)}
				err := index.collectTextConditionPage(
					timeLimitedScanContext(t), SearchRequest{MaxResults: 1},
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
		timeLimit bool
		hitWindow bool
		outOfTime bool
	}{
		{name: "time limit", timeLimit: true, outOfTime: true},
		{name: "hit window", hitWindow: true},
		{name: "time limit above the hit window", timeLimit: true, hitWindow: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				index, probe, _ := largeSearchFixture(t)
				index.documents = newFakeDocumentDirectory()
				if tc.timeLimit {
					index.documents = scanEndingDirectory{
						fakeDocumentDirectory: newFakeDocumentDirectory(),
					}
				}
				if tc.hitWindow {
					probe.secondPage.Total++
				}
				scan, err := index.scanTextConditionSecondSnapshot(
					timeLimitedScanContext(t), SearchRequest{MaxResults: 2},
					1000, len(probe.secondPage.Hits),
					textConditionScan{results: []SearchResult{{URL: "https://example.test/first"}}},
				)
				set := scan.result(2)
				if err != nil || len(set.Results) != 1 || !set.Partial ||
					set.OutOfTime != tc.outOfTime {
					t.Fatalf("set = %+v, error = %v", set, err)
				}
			})
		})
	}
}

func TestScanAboveItsHitLimitIsNotOnlyOutOfTime(t *testing.T) {
	for _, tc := range []struct {
		name      string
		limit     int
		outOfTime bool
	}{
		{"all matches fit", 1000, true},
		{"more matches than the limit", 256, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				index, _, _ := largeSearchFixture(t)
				index.documents = newFakeDocumentDirectory()
				index.largeSearchAdmission <- struct{}{}
				index.largeSearchAdmission <- struct{}{}
				scan, err := index.scanTextConditionSnapshots(
					timeLimitedScanContext(t), SearchRequest{MaxResults: 2}, 257, tc.limit,
				)
				set := scan.result(2)
				if err != nil || !set.Partial || set.OutOfTime != tc.outOfTime {
					t.Fatalf("set = %+v, error = %v", set, err)
				}
			})
		})
	}
}

func TestSecondScanKeepsTheHitLimitOfTheFirstRequest(t *testing.T) {
	for _, tc := range []struct {
		name       string
		firstRows  []SearchResult
		aboveLimit bool
	}{
		{"no row within the limit", nil, false},
		{"no row above the limit", nil, true},
		{"one row above the limit", []SearchResult{{URL: "https://example.test/first"}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				index, probe, _ := largeSearchFixture(t)
				index.documents = scanEndingDirectory{
					fakeDocumentDirectory: newFakeDocumentDirectory(),
				}
				scan, err := index.scanTextConditionSecondSnapshot(
					timeLimitedScanContext(t), SearchRequest{MaxResults: 2},
					1000, len(probe.secondPage.Hits),
					textConditionScan{results: tc.firstRows, aboveHitLimit: tc.aboveLimit},
				)
				set := scan.result(2)
				if err != nil || len(set.Results) != len(tc.firstRows) || !set.Partial ||
					set.OutOfTime == tc.aboveLimit {
					t.Fatalf("set = %+v, error = %v", set, err)
				}
			})
		})
	}
}

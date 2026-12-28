package searchindex

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/search"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

type largeSearchPageProbe struct {
	bleveIndexContract
	firstPage  *bleve.SearchResult
	secondPage *bleve.SearchResult
	failure    error
	firstCalls int
	largeCalls int
}

func (probe *largeSearchPageProbe) SearchInContext(
	_ context.Context,
	request *bleve.SearchRequest,
) (*bleve.SearchResult, error) {
	if request.Size == completeDiskSearchPageHits {
		probe.firstCalls++
		return probe.firstPage, nil
	}
	probe.largeCalls++
	return probe.secondPage, probe.failure
}

type largeSearchDirectory struct {
	documentstore.DocumentDirectory
	entered chan struct{}
	release chan struct{}
}

func (directory *largeSearchDirectory) Documents(
	ctx context.Context,
	ids []string,
) ([]documentstore.Document, []bool, error) {
	directory.entered <- struct{}{}
	select {
	case <-directory.release:
	case <-ctx.Done():
		return nil, nil, fmt.Errorf("wait for document examination: %w", context.Cause(ctx))
	}
	documents := make([]documentstore.Document, len(ids))
	present := make([]bool, len(ids))
	for position, id := range ids {
		documents[position] = documentstore.Document{NormalizedURL: id, Title: "amber lantern"}
		present[position] = true
	}
	return documents, present, nil
}

func largeSearchFixture(t *testing.T) (*BleveDiskIndex, *largeSearchPageProbe, *largeSearchDirectory) {
	t.Helper()
	firstHits := make(search.DocumentMatchCollection, completeDiskSearchPageHits)
	for position := range firstHits {
		firstHits[position] = &search.DocumentMatch{ID: fmt.Sprintf("https://sample.invalid/%04d", position)}
	}
	allHits := append(append(search.DocumentMatchCollection(nil), firstHits...),
		&search.DocumentMatch{ID: "https://sample.invalid/last"})
	firstPage := completeSearchPageProbeResult(firstHits)
	firstPage.Total = uint64(len(allHits))
	probe := &largeSearchPageProbe{firstPage: firstPage, secondPage: completeSearchPageProbeResult(allHits)}
	directory := &largeSearchDirectory{entered: make(chan struct{}, 10), release: make(chan struct{}, 10)}
	index := &BleveDiskIndex{
		alias: probe, documents: directory, largeSearchAdmission: make(chan struct{}, 2),
	}
	return index, probe, directory
}

type largeSearchOutcome struct {
	scan textConditionScan
	err  error
}

func startLargeSearch(
	ctx context.Context,
	index *BleveDiskIndex,
	first textConditionScan,
) <-chan largeSearchOutcome {
	outcome := make(chan largeSearchOutcome, 1)
	go func() {
		scan, err := index.scanTextConditionSecondSnapshot(ctx, SearchRequest{
			Query: "amber", MaxResults: 1, WithFacets: true,
		}, 1000, 1000, first)
		outcome <- largeSearchOutcome{scan: scan, err: err}
	}()
	return outcome
}

func TestLargeSearchAdmissionBoundsRequestAndExamination(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		index, probe, directory := largeSearchFixture(t)
		first := startLargeSearch(t.Context(), index, textConditionScan{})
		second := startLargeSearch(t.Context(), index, textConditionScan{})
		<-directory.entered
		<-directory.entered
		third := startLargeSearch(t.Context(), index, textConditionScan{})
		synctest.Wait()
		if probe.largeCalls != 2 || len(index.largeSearchAdmission) != 2 {
			t.Fatalf("large requests=%d admissions=%d, want 2/2", probe.largeCalls, len(index.largeSearchAdmission))
		}
		directory.release <- struct{}{}
		<-directory.entered
		synctest.Wait()
		if probe.largeCalls != 3 || len(index.largeSearchAdmission) != 2 {
			t.Fatalf("large requests=%d admissions=%d, want 3/2", probe.largeCalls, len(index.largeSearchAdmission))
		}
		for range 3 {
			directory.release <- struct{}{}
		}
		<-directory.entered
		<-directory.entered
		<-directory.entered
		for range 3 {
			directory.release <- struct{}{}
		}
		for _, result := range []<-chan largeSearchOutcome{first, second, third} {
			if outcome := <-result; outcome.err != nil || outcome.scan.total != 257 {
				t.Fatalf("large search total=%d error=%v", outcome.scan.total, outcome.err)
			}
		}
		if len(index.largeSearchAdmission) != 0 {
			t.Fatalf("retained admissions=%d", len(index.largeSearchAdmission))
		}
	})
}

func TestLargeSearchAdmissionWaitPreservesFirstRows(t *testing.T) {
	for _, tc := range []struct {
		name      string
		cause     error
		wantError error
	}{
		{name: "budget", cause: ErrCompleteSearchBudgetExceeded},
		{name: "caller cancellation", cause: context.Canceled, wantError: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				index, probe, _ := largeSearchFixture(t)
				index.largeSearchAdmission <- struct{}{}
				index.largeSearchAdmission <- struct{}{}
				first := textConditionScan{results: []SearchResult{{URL: "https://sample.invalid/first"}}}
				ctx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)
				result := startLargeSearch(ctx, index, first)
				synctest.Wait()
				if probe.largeCalls != 0 {
					t.Fatalf("large request started while slots were full")
				}
				cancel(tc.cause)
				outcome := <-result
				if !errors.Is(outcome.err, tc.wantError) || len(outcome.scan.results) != 1 ||
					outcome.scan.results[0].URL != first.results[0].URL ||
					outcome.scan.endedEarly != (tc.wantError == nil) {
					t.Fatalf("rows=%v early=%t error=%v", outcome.scan.results, outcome.scan.endedEarly, outcome.err)
				}
				if tc.wantError == nil {
					set := outcome.scan.result(2)
					if set.Total != 1 || !set.TotalLowerBound || !set.Partial || len(set.Facets) != 0 {
						t.Fatalf("budget result=%#v", set)
					}
				}
				if len(index.largeSearchAdmission) != 2 {
					t.Fatalf("retained admissions=%d, want 2", len(index.largeSearchAdmission))
				}
			})
		})
	}
}

func TestLargeSearchAdmissionReleasesAfterSecondRequestFailure(t *testing.T) {
	index, probe, _ := largeSearchFixture(t)
	failure := errors.New("synthetic search failure")
	probe.failure = failure
	first := textConditionScan{results: []SearchResult{{URL: "https://sample.invalid/first"}}}
	scan, err := index.scanTextConditionSecondSnapshot(t.Context(), SearchRequest{MaxResults: 1}, 1000, 1000, first)
	if !errors.Is(err, failure) || len(scan.results) != 1 || len(index.largeSearchAdmission) != 0 {
		t.Fatalf("rows=%v admissions=%d error=%v", scan.results, len(index.largeSearchAdmission), err)
	}
}

func TestLargeSearchAdmissionLeavesFirstRequestUnblocked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		index, probe, directory := largeSearchFixture(t)
		index.largeSearchAdmission <- struct{}{}
		index.largeSearchAdmission <- struct{}{}
		result := make(chan largeSearchOutcome, 1)
		go func() {
			scan, err := index.scanTextConditionSnapshots(t.Context(), SearchRequest{
				Query: "amber", MaxResults: 1, WithFacets: true,
			}, 257, 1000)
			result <- largeSearchOutcome{scan: scan, err: err}
		}()
		<-directory.entered
		directory.release <- struct{}{}
		synctest.Wait()
		if probe.firstCalls != 1 || probe.largeCalls != 0 {
			t.Fatalf("first/large requests=%d/%d, want 1/0", probe.firstCalls, probe.largeCalls)
		}
		<-index.largeSearchAdmission
		<-directory.entered
		directory.release <- struct{}{}
		<-directory.entered
		directory.release <- struct{}{}
		if outcome := <-result; outcome.err != nil || outcome.scan.total != 257 {
			t.Fatalf("total=%d error=%v", outcome.scan.total, outcome.err)
		}
		if len(index.largeSearchAdmission) != 1 {
			t.Fatalf("retained admissions=%d, want 1", len(index.largeSearchAdmission))
		}
	})
}

package searchindex

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/search"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

type textConditionPageProbe struct {
	bleveIndexContract
	page      *bleve.SearchResult
	err       error
	secondErr error
	requests  []*bleve.SearchRequest
	wait      bool
}

func (probe *textConditionPageProbe) SearchInContext(
	ctx context.Context,
	request *bleve.SearchRequest,
) (*bleve.SearchResult, error) {
	probe.requests = append(probe.requests, request)
	if probe.secondErr != nil && len(probe.requests) == 2 {
		return nil, probe.secondErr
	}
	if probe.wait {
		<-ctx.Done()
		return nil, fmt.Errorf("read search page: %w", ctx.Err())
	}
	return probe.page, probe.err
}

type cancelingTextDirectory struct {
	*fakeDocumentDirectory
	cancel context.CancelFunc
}

func (directory *cancelingTextDirectory) Document(
	ctx context.Context,
	id string,
) (documentstore.Document, bool, error) {
	doc, found, err := directory.fakeDocumentDirectory.Document(ctx, id)
	directory.cancel()
	return doc, found, err
}

func TestTextConditionScanReportsPageFailuresAndBudget(t *testing.T) {
	failure := errors.New("page failed")
	for _, tc := range []struct {
		name        string
		probe       *textConditionPageProbe
		wantError   error
		wantPartial bool
	}{
		{"read failure", &textConditionPageProbe{err: failure}, failure, false},
		{"failed shard", &textConditionPageProbe{page: &bleve.SearchResult{Status: &bleve.SearchStatus{Failed: 1, Total: 1}}}, errIncompleteBleveSearch, false},
		{"short page", &textConditionPageProbe{page: &bleve.SearchResult{Total: 1}}, errIncompleteBleveSearch, false},
		{"empty result", &textConditionPageProbe{page: &bleve.SearchResult{}}, nil, false},
		{"budget ends during read", &textConditionPageProbe{wait: true}, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			index := &BleveDiskIndex{alias: tc.probe}
			ctx := t.Context()
			if tc.probe.wait {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 40*time.Millisecond)
				defer cancel()
			}
			result, _, err := index.searchBoundedHitsWithin(
				ctx,
				SearchRequest{MaxResults: 1},
				1,
				2,
			)
			if !errors.Is(err, tc.wantError) || result.Partial != tc.wantPartial ||
				result.TotalLowerBound != tc.wantPartial {
				t.Fatalf(
					"partial=%t lower=%t error=%v",
					result.Partial,
					result.TotalLowerBound,
					err,
				)
			}
		})
	}
}

func TestTextConditionSnapshotUsesBroadWindowAboveHitLimit(t *testing.T) {
	failure := errors.New("second snapshot failed")
	for _, tc := range []struct {
		total    uint64
		wantSize int
	}{
		{completeDiskSearchMaximumHits - 1, completeDiskSearchMaximumHits},
		{completeDiskSearchMaximumHits, completeDiskSearchMaximumHits},
		{completeDiskSearchMaximumHits + 1, completeDiskSearchBroadWindowHits},
	} {
		t.Run(fmt.Sprintf("total=%d", tc.total), func(t *testing.T) {
			hits := make(search.DocumentMatchCollection, completeDiskSearchPageHits)
			for position := range hits {
				hits[position] = &search.DocumentMatch{ID: fmt.Sprintf("missing-%d", position)}
			}
			page := completeSearchPageProbeResult(hits)
			page.Total = tc.total
			probe := &textConditionPageProbe{page: page, secondErr: failure}
			index := &BleveDiskIndex{alias: probe, documents: newFakeDocumentDirectory()}
			_, _, err := index.searchBoundedHitsWithin(
				t.Context(), SearchRequest{MaxResults: 1, WithFacets: true},
				int(tc.total), completeDiskSearchMaximumHits,
			)
			if !errors.Is(err, failure) || len(probe.requests) != 2 {
				t.Fatalf("requests=%d error=%v", len(probe.requests), err)
			}
			if probe.requests[0].Size != completeDiskSearchPageHits ||
				probe.requests[1].Size != tc.wantSize {
				t.Fatalf("request sizes=%d,%d, want %d,%d", probe.requests[0].Size,
					probe.requests[1].Size, completeDiskSearchPageHits, tc.wantSize)
			}
		})
	}
}

func TestTextConditionPageRequestsExplanations(t *testing.T) {
	for _, tc := range []struct {
		name        string
		explain     bool
		fieldScores bool
		want        bool
	}{
		{name: "neither"},
		{name: "explain", explain: true, want: true},
		{name: "field scores", fieldScores: true, want: true},
		{name: "both", explain: true, fieldScores: true, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probe := &textConditionPageProbe{page: completeSearchPageProbeResult(nil)}
			index := &BleveDiskIndex{alias: probe}
			_, err := index.textConditionPage(t.Context(), SearchRequest{
				Explain: tc.explain, IncludeFieldScores: tc.fieldScores,
			}, completeDiskSearchPageHits)
			if err != nil || len(probe.requests) != 1 {
				t.Fatalf("requests=%d error=%v", len(probe.requests), err)
			}
			if probe.requests[0].Explain != tc.want {
				t.Fatalf("explain=%t, want %t", probe.requests[0].Explain, tc.want)
			}
		})
	}
}

func TestTextConditionPageKeepsOrphanAndAdmittedDocument(t *testing.T) {
	doc := documentstore.Document{NormalizedURL: "https://example.test/one", Title: "amber lantern"}
	index := &BleveDiskIndex{documents: newFakeDocumentDirectory(doc)}
	page := completeSearchPageProbeResult(search.DocumentMatchCollection{
		{ID: "https://example.test/missing"}, {ID: doc.NormalizedURL},
	})
	scan := textConditionScan{facets: newFacetCollector(false)}
	err := index.collectTextConditionPage(t.Context(), SearchRequest{
		RequiredPhrases: []string{"amber lantern"}, CandidateOnly: true, MaxResults: 2,
	}, page, &scan, true)
	if err != nil || scan.endedEarly || len(scan.orphans) != 1 ||
		scan.orphans[0] != "https://example.test/missing" ||
		len(scan.results) != 1 ||
		scan.results[0].URL != doc.NormalizedURL {
		t.Fatalf(
			"early=%t orphans=%v rows=%d error=%v",
			scan.endedEarly,
			scan.orphans,
			len(scan.results),
			err,
		)
	}
}

func TestTextConditionPageStopsAtBudgetAndPropagatesEvidenceCancellation(t *testing.T) {
	doc := documentstore.Document{NormalizedURL: "https://example.test/one", Title: "amber lantern"}
	page := completeSearchPageProbeResult(search.DocumentMatchCollection{{ID: doc.NormalizedURL}})
	budget, stop := context.WithCancelCause(t.Context())
	stop(ErrCompleteSearchBudgetExceeded)
	scan := textConditionScan{facets: newFacetCollector(false)}
	index := &BleveDiskIndex{documents: newFakeDocumentDirectory(doc)}
	err := index.collectTextConditionPage(budget, SearchRequest{MaxResults: 1}, page, &scan, true)
	if err != nil || !scan.endedEarly || len(scan.results) != 0 {
		t.Fatalf("early=%t error=%v", scan.endedEarly, err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	index.documents = &cancelingTextDirectory{
		fakeDocumentDirectory: newFakeDocumentDirectory(doc),
		cancel:                cancel,
	}
	scan = textConditionScan{facets: newFacetCollector(false)}
	err = index.collectTextConditionPage(
		ctx,
		SearchRequest{Query: "amber", MaxResults: 1},
		page,
		&scan,
		true,
	)
	if !errors.Is(err, context.Canceled) || scan.endedEarly {
		t.Fatalf("early=%t error=%v", scan.endedEarly, err)
	}
}

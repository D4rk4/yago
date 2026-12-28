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
	page *bleve.SearchResult
	err  error
	wait bool
}

func (probe *textConditionPageProbe) SearchInContext(
	ctx context.Context,
	_ *bleve.SearchRequest,
) (*bleve.SearchResult, error) {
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

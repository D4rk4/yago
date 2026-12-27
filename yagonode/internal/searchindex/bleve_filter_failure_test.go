package searchindex

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/document"
	"github.com/blevesearch/bleve/v2/mapping"
	"github.com/blevesearch/bleve/v2/search"
	bleveindex "github.com/blevesearch/bleve_index_api"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

type filterFailureMapping struct {
	mapping.IndexMapping
	err error
}

func (m filterFailureMapping) MapDocument(*document.Document, any) error {
	return m.err
}

func TestBleveFilterStagingPropagatesMappingFailure(t *testing.T) {
	source := filterParityDocuments()[0]
	indexed, err := newBleveFilterDocument(source)
	if err != nil {
		t.Fatal(err)
	}
	index := newFilterUpgradeFixture(t, []documentstore.Document{source})
	number := diskShardNumber(index.shards, documentID(source))
	original := index.shards[number]
	failure := errors.New("synthetic mapping failure")
	index.shards[number] = searchMappingProbeIndex{
		bleveIndexContract: original,
		indexMapping:       filterFailureMapping{IndexMapping: original.Mapping(), err: failure},
	}
	if err := index.Index(t.Context(), source); !errors.Is(err, failure) {
		t.Fatalf("disk mapping failure = %v", err)
	}
	stored, skip, err := index.readBleveFilterUpgradeDocument(t.Context(), documentID(source))
	if err != nil || skip {
		t.Fatalf("upgrade read skipped=%t error=%v", skip, err)
	}
	if _, _, err := index.commitBleveFilterUpgrade(
		t.Context(), []bleveFilterUpgradeDocument{stored},
	); !errors.Is(err, failure) {
		t.Fatalf("upgrade mapping failure = %v", err)
	}
	index.shards[number] = original
	if err := index.Index(t.Context(), source); err != nil {
		t.Fatalf("disk recovery = %v", err)
	}
	if err := stageBleveFilterDocument(
		original.NewBatch(),
		original,
		"",
		indexed,
		source,
	); !errors.Is(
		err,
		bleve.ErrorEmptyID,
	) {
		t.Fatalf("empty staged ID = %v", err)
	}
	if err := stageBleveFilterDocument(
		original.NewBatch(),
		original,
		documentID(source),
		indexed,
		source,
	); err != nil {
		t.Fatalf("valid staged ID = %v", err)
	}
}

func TestBleveMemoryFilterStagingPropagatesMappingFailure(t *testing.T) {
	index, err := NewBleveMemoryIndex(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	original := index.index
	failure := errors.New("synthetic mapping failure")
	index.index = searchMappingProbeIndex{
		bleveIndexContract: original,
		indexMapping:       filterFailureMapping{IndexMapping: original.Mapping(), err: failure},
	}
	source := filterParityDocuments()[0]
	if err := index.Index(t.Context(), source); !errors.Is(err, failure) {
		t.Fatalf("memory mapping failure = %v", err)
	}
	index.index = original
	if err := index.Index(t.Context(), source); err != nil {
		t.Fatalf("memory recovery = %v", err)
	}
}

func TestBleveFilterIntersectionRefusesSchemaReadFailure(t *testing.T) {
	failure := errors.New("synthetic schema failure")
	filter := &bleveSearchDeadlineQueryProbe{}
	ranked := &bleveSearchDeadlineQueryProbe{}
	query := bleveFilterIntersection{bleve.NewConjunctionQuery(ranked, filter)}
	opened, err := query.Searcher(
		t.Context(),
		filterSchemaReaderProbe{err: failure},
		nil,
		search.SearcherOptions{},
	)
	if opened != nil || !errors.Is(err, failure) || filter.calls != 0 || ranked.calls != 0 {
		t.Fatalf("opened=%v ranked=%d filter=%d error=%v", opened, ranked.calls, filter.calls, err)
	}
}

func TestBleveFilterIntersectionClosesAbsentAndSuccessfulOpenings(t *testing.T) {
	failure := errors.New("synthetic open failure")
	reader := filterSchemaReaderProbe{terms: &bleveSearchDeadlineTermReaderProbe{}}
	for _, failed := range []string{"filter", "ranked"} {
		t.Run(failed, func(t *testing.T) {
			filter := newBleveLexicalCandidateSearcherProbe()
			ranked := newBleveLexicalCandidateSearcherProbe()
			filterQuery := &bleveSearchDeadlineQueryProbe{searcher: filter}
			rankedQuery := &bleveSearchDeadlineQueryProbe{searcher: ranked}
			if failed == "filter" {
				filterQuery.searcher, filterQuery.err = nil, failure
			} else {
				rankedQuery.searcher, rankedQuery.err = nil, failure
			}
			query := bleveFilterIntersection{bleve.NewConjunctionQuery(rankedQuery, filterQuery)}
			opened, err := query.Searcher(t.Context(), reader, nil, search.SearcherOptions{})
			if opened != nil || !errors.Is(err, failure) || (failed == "ranked" && !filter.closed) {
				t.Fatalf("opened=%v filter closed=%t error=%v", opened, filter.closed, err)
			}
		})
	}
	opened := newBleveLexicalCandidateSearcherProbe()
	if err := closeBleveFilterSearcher(opened); err != nil || !opened.closed {
		t.Fatalf("successful close = %v, closed=%t", err, opened.closed)
	}
}

type filterCountPageFault struct {
	bleveIndexContract
	short bool
}

func (p filterCountPageFault) SearchInContext(
	ctx context.Context,
	req *bleve.SearchRequest,
) (*bleve.SearchResult, error) {
	result, err := p.bleveIndexContract.SearchInContext(ctx, req)
	if err != nil {
		return result, fmt.Errorf("search page: %w", err)
	}
	if p.short && req.Score == bleve.ScoreNone && len(req.SearchAfter) == 0 {
		result.Hits = result.Hits[:len(result.Hits)-1]
	}
	return result, nil
}

func TestFacetCountRejectsIncompleteFirstPage(t *testing.T) {
	index, _ := facetReorderIndex(t)
	request := SearchRequest{Query: "amber lantern", MaxResults: 3, WithFacets: true}
	control, err := index.Search(t.Context(), request)
	if err != nil || control.Total != 300 || control.TotalLowerBound || control.Partial {
		t.Fatalf("complete result=%#v error=%v", control, err)
	}
	index.alias = filterCountPageFault{bleveIndexContract: index.alias, short: true}
	result, err := index.Search(t.Context(), request)
	if !errors.Is(err, errIncompleteBleveSearch) || result.Total != 0 || len(result.Facets) != 0 {
		t.Fatalf("incomplete result=%#v error=%v", result, err)
	}
}

type filterCountCancellationDirectory struct {
	*fakeDocumentDirectory
	cancel context.CancelFunc
}

func (d filterCountCancellationDirectory) Documents(
	_ context.Context,
	ids []string,
) ([]documentstore.Document, []bool, error) {
	documents := make([]documentstore.Document, len(ids))
	present := make([]bool, len(ids))
	for position, id := range ids {
		documents[position], present[position] = d.documents[id]
	}
	d.cancel()
	return documents, present, nil
}

func TestFacetCountCancellationAfterDocumentReadReturnsError(t *testing.T) {
	index, _ := facetReorderIndex(t)
	request := SearchRequest{Query: "amber lantern", MaxResults: 3, WithFacets: true}
	control, err := index.Search(t.Context(), request)
	if err != nil || control.Total != 300 || control.TotalLowerBound || control.Partial {
		t.Fatalf("complete result=%#v error=%v", control, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	index.documents = filterCountCancellationDirectory{
		fakeDocumentDirectory: index.documents.(*fakeDocumentDirectory), cancel: cancel,
	}
	result, err := index.Search(ctx, request)
	if !errors.Is(err, context.Canceled) || result.Total != 0 || len(result.Facets) != 0 {
		t.Fatalf("canceled result=%#v error=%v", result, err)
	}
}

func TestBleveFilterSearcherAdvanceAndClose(t *testing.T) {
	identity := bleveindex.IndexInternalID("match")
	filter := newBleveLexicalCandidateSearcherProbe(identity)
	ranked := newBleveLexicalCandidateSearcherProbe(identity)
	query := bleveFilterIntersection{bleve.NewConjunctionQuery(
		&bleveSearchDeadlineQueryProbe{searcher: ranked},
		&bleveSearchDeadlineQueryProbe{searcher: filter},
	)}
	reader := filterSchemaReaderProbe{terms: &bleveSearchDeadlineTermReaderProbe{}}
	opened, err := query.Searcher(t.Context(), reader, nil, search.SearcherOptions{Explain: true})
	if err != nil {
		t.Fatal(err)
	}
	searchContext := &search.SearchContext{
		DocumentMatchPool: search.NewDocumentMatchPool(opened.DocumentMatchPoolSize(), 0),
	}
	match, err := opened.Advance(searchContext, identity)
	if err != nil || match == nil || string(match.IndexInternalID) != string(identity) {
		t.Fatalf("advanced match=%v error=%v", match, err)
	}
	if err := opened.Close(); err != nil || !ranked.closed || !filter.closed {
		t.Fatalf("close=%v ranked=%t filter=%t", err, ranked.closed, filter.closed)
	}
}

func TestStoredCandidateSetEmptyPageDoesNotReadDirectory(t *testing.T) {
	directory := &batchPresenceDocumentDirectory{}
	index := &BleveDiskIndex{
		documents:        directory,
		documentPresence: directory,
		storedCandidates: true,
	}
	projections, found, err := index.loadSearchHitProjections(
		t.Context(),
		nil,
		SearchRequest{CandidateOnly: true},
	)
	if err != nil || len(projections) != 0 || len(found) != 0 || directory.batchCalls != 0 {
		t.Fatalf(
			"empty page projections=%v found=%v calls=%d error=%v",
			projections,
			found,
			directory.batchCalls,
			err,
		)
	}
}

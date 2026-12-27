package searchindex

import (
	"context"
	"errors"
	"fmt"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/mapping"
	"github.com/blevesearch/bleve/v2/search"
	blevequery "github.com/blevesearch/bleve/v2/search/query"
	bleveindex "github.com/blevesearch/bleve_index_api"
)

type bleveFilterIntersection struct {
	*blevequery.ConjunctionQuery
}

func withBleveFilterCandidates(ranked blevequery.Query, req SearchRequest) blevequery.Query {
	candidates := bleveFilterCandidates(req)
	if candidates == nil {
		return ranked
	}
	return bleveFilterIntersection{bleve.NewConjunctionQuery(ranked, candidates)}
}

func (query bleveFilterIntersection) Searcher(
	ctx context.Context,
	reader bleveindex.IndexReader,
	indexMapping mapping.IndexMapping,
	options search.SearcherOptions,
) (search.Searcher, error) {
	complete, err := bleveFilterSchemaComplete(ctx, reader)
	if err != nil {
		return nil, err
	}
	candidates := query.Conjuncts[1]
	if !complete {
		missing := bleve.NewBooleanQuery()
		missing.AddMustNot(bleveFilterTerm(bleveFilterSchemaField, bleveFilterSchema))
		candidates = bleve.NewDisjunctionQuery(candidates, missing)
	}
	filter := &bleveFilterCandidateQuery{Query: candidates}
	combined, err := bleve.NewConjunctionQuery(
		filter,
		bleveFilterRankedQuery{Query: query.Conjuncts[0]},
	).Searcher(ctx, reader, indexMapping, options)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("intersect filter candidates: %w", err), filter.closeErr)
	}
	return bleveFilterSearch{Searcher: combined, explained: options.Explain}, nil
}

type bleveFilterCandidateQuery struct {
	blevequery.Query
	closeErr error
}

func (q *bleveFilterCandidateQuery) Searcher(
	ctx context.Context,
	reader bleveindex.IndexReader,
	indexMapping mapping.IndexMapping,
	_ search.SearcherOptions,
) (search.Searcher, error) {
	filter, err := q.Query.Searcher(
		ctx,
		reader,
		indexMapping,
		search.SearcherOptions{Score: bleve.ScoreNone},
	)
	if err != nil {
		if filter != nil {
			return nil, errors.Join(fmt.Errorf("open filter candidates: %w", err), filter.Close())
		}
		return nil, fmt.Errorf("open filter candidates: %w", err)
	}
	return &bleveNeutralFilter{Searcher: filter, closeErr: &q.closeErr}, nil
}

type bleveFilterRankedQuery struct {
	blevequery.Query
}

func (q bleveFilterRankedQuery) Searcher(
	ctx context.Context,
	reader bleveindex.IndexReader,
	indexMapping mapping.IndexMapping,
	options search.SearcherOptions,
) (search.Searcher, error) {
	ranked, err := q.Query.Searcher(ctx, reader, indexMapping, options)
	if err != nil {
		if ranked != nil {
			return nil, errors.Join(fmt.Errorf("open ranked search: %w", err), ranked.Close())
		}
		return nil, fmt.Errorf("open ranked search: %w", err)
	}
	return bleveRankedFilter{ranked}, nil
}

func bleveFilterSchemaComplete(ctx context.Context, reader bleveindex.IndexReader) (bool, error) {
	count, err := reader.DocCount()
	if err != nil {
		return false, fmt.Errorf("count filter documents: %w", err)
	}
	terms, err := reader.TermFieldReader(
		ctx,
		[]byte(bleveFilterSchema),
		bleveFilterSchemaField,
		false,
		false,
		false,
	)
	if err != nil {
		return false, fmt.Errorf("open filter version: %w", err)
	}
	frequency := terms.Count()
	closeErr := terms.Close()
	if closeErr != nil {
		return false, fmt.Errorf("close filter version: %w", closeErr)
	}
	if cause := context.Cause(ctx); cause != nil {
		return false, fmt.Errorf("count filter version: %w", cause)
	}
	return frequency == count, nil
}

type bleveNeutralFilter struct {
	search.Searcher
	closeErr *error
}

func (filter *bleveNeutralFilter) Close() error {
	*filter.closeErr = filter.Searcher.Close()
	return *filter.closeErr
}

func (bleveNeutralFilter) Weight() float64      { return 0 }
func (bleveNeutralFilter) SetQueryNorm(float64) {}

type bleveRankedFilter struct {
	search.Searcher
}

func (bleveRankedFilter) SetQueryNorm(float64) {}

type bleveFilterSearch struct {
	search.Searcher
	explained bool
}

func (s bleveFilterSearch) Next(ctx *search.SearchContext) (*search.DocumentMatch, error) {
	return s.preserveExplanation(s.Searcher.Next(ctx))
}

func (s bleveFilterSearch) Advance(
	ctx *search.SearchContext,
	id bleveindex.IndexInternalID,
) (*search.DocumentMatch, error) {
	return s.preserveExplanation(s.Searcher.Advance(ctx, id))
}

func (s bleveFilterSearch) preserveExplanation(
	match *search.DocumentMatch,
	err error,
) (*search.DocumentMatch, error) {
	if match != nil && s.explained {
		for _, child := range match.Expl.Children {
			if child != nil {
				match.Expl = child
				break
			}
		}
	}
	return match, err
}

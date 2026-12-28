package searchindex

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/blevesearch/bleve/v2"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

type filterRowProgressProbe struct {
	bleveIndexContract
	index       *BleveDiskIndex
	deleteAfter int
	failedPage  int
	pages       int
	deleted     int
	totals      []uint64
	sizes       []int
	hits        [][]string
}

func (probe *filterRowProgressProbe) SearchInContext(
	ctx context.Context,
	request *bleve.SearchRequest,
) (*bleve.SearchResult, error) {
	request.Query = bleve.NewMatchAllQuery()
	result, err := probe.bleveIndexContract.SearchInContext(ctx, request)
	if err != nil {
		return result, fmt.Errorf("search page: %w", err)
	}
	probe.pages++
	probe.totals = append(probe.totals, result.Total)
	probe.sizes = append(probe.sizes, request.Size)
	ids := make([]string, len(result.Hits))
	for position, hit := range result.Hits {
		ids[position] = hit.ID
	}
	probe.hits = append(probe.hits, ids)
	if probe.pages == probe.failedPage {
		result.Status = &bleve.SearchStatus{Total: 1, Failed: 1}
	}
	if probe.pages == probe.deleteAfter {
		batch := probe.index.shards[0].NewBatch()
		for _, page := range probe.hits {
			for _, id := range page {
				batch.Delete(id)
				probe.deleted++
			}
		}
		probe.index.mutationMu.Lock()
		err := probe.index.shards[0].Batch(batch)
		probe.index.recordWrite()
		probe.index.mutationMu.Unlock()
		if err != nil {
			return nil, fmt.Errorf("delete scanned documents: %w", err)
		}
	}
	return result, nil
}

func filterRowProgressIndex(t *testing.T, count int) (*BleveDiskIndex, *filterRowProgressProbe) {
	t.Helper()
	documents := make([]documentstore.Document, count)
	for position := range documents {
		documents[position] = documentstore.Document{
			NormalizedURL: fmt.Sprintf("https://sample.invalid/%04d", position),
			Title:         "amber lantern",
			Language:      "en",
		}
	}
	index := newFilterDiskFixture(t, newFakeDocumentDirectory(documents...), documents, 1)
	return index, &filterRowProgressProbe{bleveIndexContract: index.alias, index: index}
}

func filterRowProgressRequest(count int) SearchRequest {
	return SearchRequest{
		Query: "amber lantern", RequiredPhrases: []string{"amber lantern"}, MaxResults: count,
	}
}

func TestTextConditionRowsReachRemainingPagesAfterLargeDeletion(t *testing.T) {
	const count = 800
	index, probe := filterRowProgressIndex(t, count)
	index.alias = probe
	request := filterRowProgressRequest(count + 1)
	control, err := index.Search(t.Context(), request)
	if err != nil || len(control.Results) != count || control.Total != count ||
		control.Partial || control.TotalLowerBound {
		t.Fatalf("unchanged rows=%d total=%d partial=%t lower=%t error=%v",
			len(control.Results), control.Total, control.Partial, control.TotalLowerBound, err)
	}
	probe.pages, probe.totals, probe.sizes, probe.hits = 0, nil, nil, nil
	probe.deleteAfter = 2
	result, err := index.Search(t.Context(), request)
	if err != nil || probe.deleted != count+completeDiskSearchPageHits || probe.pages != 2 ||
		probe.totals[1] != count || probe.sizes[1] != completeDiskSearchMaximumHits ||
		len(
			result.Results,
		) != count || result.Total != count || result.Partial || result.TotalLowerBound {
		t.Fatalf(
			"deleted=%d pages=%d totals=%v sizes=%v rows=%d total=%d partial=%t lower=%t error=%v",
			probe.deleted,
			probe.pages,
			probe.totals,
			probe.sizes,
			len(result.Results),
			result.Total,
			result.Partial,
			result.TotalLowerBound,
			err,
		)
	}
	for position, row := range result.Results {
		if want := fmt.Sprintf("https://sample.invalid/%04d", position); row.DocumentID != want {
			t.Fatalf("row %d = %q, want %q", position, row.DocumentID, want)
		}
	}
}

func TestTextConditionRowsRejectFailedLaterShard(t *testing.T) {
	const count = 300
	index, probe := filterRowProgressIndex(t, count)
	index.alias = probe
	request := filterRowProgressRequest(count)
	control, err := index.Search(t.Context(), request)
	if err != nil || len(control.Results) != count || control.Total != count ||
		control.Partial || control.TotalLowerBound {
		t.Fatalf("complete rows=%d total=%d error=%v", len(control.Results), control.Total, err)
	}
	probe.pages, probe.totals, probe.sizes, probe.hits = 0, nil, nil, nil
	probe.failedPage = 2
	result, err := index.Search(t.Context(), request)
	if !errors.Is(err, errIncompleteBleveSearch) || probe.pages != 2 ||
		len(result.Results) != 0 || result.Total != 0 {
		t.Fatalf(
			"rows=%d total=%d pages=%d error=%v",
			len(result.Results),
			result.Total,
			probe.pages,
			err,
		)
	}
}

func TestTextConditionRowsPreserveExactPageMultiple(t *testing.T) {
	const count = 2 * completeDiskSearchPageHits
	index, probe := filterRowProgressIndex(t, count)
	index.alias = probe
	result, err := index.Search(t.Context(), filterRowProgressRequest(count))
	if err != nil || len(result.Results) != count || result.Total != count ||
		result.Partial || result.TotalLowerBound {
		t.Fatalf("rows=%d total=%d partial=%t lower=%t error=%v", len(result.Results),
			result.Total, result.Partial, result.TotalLowerBound, err)
	}
	for position, row := range result.Results {
		if want := fmt.Sprintf("https://sample.invalid/%04d", position); row.DocumentID != want {
			t.Fatalf("row %d = %q, want %q", position, row.DocumentID, want)
		}
	}
}

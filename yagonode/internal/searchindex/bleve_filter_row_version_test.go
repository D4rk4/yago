package searchindex

import (
	"context"
	"fmt"
	"testing"

	"github.com/blevesearch/bleve/v2"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

type balancedFilterRows struct {
	bleveIndexContract
	index     *BleveDiskIndex
	directory *fakeDocumentDirectory
	moved     string
	before    int
	after     int
	pages     int
}

func (probe *balancedFilterRows) SearchInContext(
	ctx context.Context,
	request *bleve.SearchRequest,
) (*bleve.SearchResult, error) {
	page, err := probe.bleveIndexContract.SearchInContext(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("read rows: %w", err)
	}
	if request.Score == bleve.ScoreNone {
		return page, nil
	}
	probe.pages++
	if probe.pages != 1 {
		return page, nil
	}
	all := *request
	all.Size = 1000
	all.SetSearchAfter(nil)
	before, err := probe.bleveIndexContract.SearchInContext(ctx, &all)
	if err != nil {
		return nil, fmt.Errorf("read original rows: %w", err)
	}
	probe.before = len(before.Hits)
	probe.moved = before.Hits[probe.before-1].ID
	document := probe.directory.documents[probe.moved]
	document.Title = "amber lantern"
	probe.directory.documents[probe.moved] = document
	if err := probe.index.Index(ctx, document); err != nil {
		return nil, err
	}
	deleted := page.Hits[0].ID
	if err := probe.index.Delete(ctx, deleted); err != nil {
		return nil, err
	}
	delete(probe.directory.documents, deleted)
	after, err := probe.bleveIndexContract.SearchInContext(ctx, &all)
	if err != nil {
		return nil, fmt.Errorf("read changed rows: %w", err)
	}
	for position, hit := range after.Hits {
		if hit.ID == probe.moved {
			probe.after = position + 1
			break
		}
	}
	return page, nil
}

func TestTextConditionRowsDetectBalancedWrites(t *testing.T) {
	for _, shards := range []int{1, diskShardCount} {
		t.Run(fmt.Sprintf("shards=%d", shards), func(t *testing.T) {
			checkTextConditionRowsDetectBalancedWrites(t, shards)
		})
	}
}

func checkTextConditionRowsDetectBalancedWrites(t *testing.T, shards int) {
	t.Helper()
	documents := make([]documentstore.Document, 600)
	for position := range documents {
		documents[position] = documentstore.Document{
			NormalizedURL: fmt.Sprintf("https://rows-test.invalid/%04d", position),
			Title:         "other", ExtractedText: "amber lantern", Language: "en",
		}
	}
	directory := newFakeDocumentDirectory(documents...)
	index := newFilterDiskFixture(t, directory, documents, shards)
	request := SearchRequest{
		Query:      "amber lantern",
		Language:   "en",
		MaxResults: 700,
		WithFacets: true,
	}
	control, err := index.Search(t.Context(), request)
	if err != nil || len(control.Results) != len(documents) || control.Total != len(documents) ||
		control.Partial || control.TotalLowerBound {
		t.Fatalf("unchanged rows=%d total=%d partial=%t error=%v", len(control.Results),
			control.Total, control.Partial, err)
	}
	probe := &balancedFilterRows{
		bleveIndexContract: index.alias,
		index:              index,
		directory:          directory,
	}
	index.alias = probe
	result, err := index.Search(t.Context(), request)
	if err != nil || probe.pages < 2 || probe.before <= completeDiskSearchPageHits ||
		probe.after == 0 || probe.after > completeDiskSearchPageHits {
		t.Fatalf("pages=%d ranks=%d/%d error=%v", probe.pages, probe.before, probe.after, err)
	}
	seen := make(map[string]bool, len(result.Results))
	for _, row := range result.Results {
		if seen[row.DocumentID] {
			t.Fatalf("duplicate document %q", row.DocumentID)
		}
		seen[row.DocumentID] = true
	}
	if !seen[probe.moved] || len(result.Results) != 599 || result.Partial ||
		result.Total != 599 || result.TotalLowerBound {
		t.Fatalf("moved=%t rows=%d total=%d lower=%t partial=%t", seen[probe.moved],
			len(result.Results), result.Total, result.TotalLowerBound, result.Partial)
	}
}

func TestTextConditionRowsWithoutWritesAtPageMultiple(t *testing.T) {
	for _, shards := range []int{1, diskShardCount} {
		t.Run(fmt.Sprintf("shards=%d", shards), func(t *testing.T) {
			documents := make([]documentstore.Document, 2*completeDiskSearchPageHits)
			for position := range documents {
				documents[position] = documentstore.Document{
					NormalizedURL: fmt.Sprintf("https://rows-test.invalid/%04d", position),
					Title:         "amber lantern", Language: "en",
				}
			}
			index := newFilterDiskFixture(
				t,
				newFakeDocumentDirectory(documents...),
				documents,
				shards,
			)
			request := filterRowProgressRequest(len(documents) + 1)
			result, err := index.Search(t.Context(), request)
			if err != nil || len(result.Results) != len(documents) ||
				result.Total != len(documents) ||
				result.Partial ||
				result.TotalLowerBound {
				t.Fatalf("rows=%d total=%d lower=%t partial=%t error=%v", len(result.Results),
					result.Total, result.TotalLowerBound, result.Partial, err)
			}
		})
	}
}

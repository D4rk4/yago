package searchindex

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/blevesearch/bleve/v2"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

type snapshotWriteDirectory struct {
	*fakeDocumentDirectory
	index   *BleveDiskIndex
	armed   bool
	written bool
	later   documentstore.Document
}

func (directory *snapshotWriteDirectory) Document(
	ctx context.Context,
	id string,
) (documentstore.Document, bool, error) {
	if directory.armed && !directory.written {
		directory.written = true
		directory.documents[documentID(directory.later)] = directory.later
		if err := directory.index.Index(ctx, directory.later); err != nil {
			return documentstore.Document{}, false, err
		}
	}
	return directory.fakeDocumentDirectory.Document(ctx, id)
}

type snapshotWriteProbe struct {
	bleveIndexContract
	index     *BleveDiskIndex
	directory *snapshotWriteDirectory
	added     documentstore.Document
	sizes     []int
}

func (probe *snapshotWriteProbe) SearchInContext(
	ctx context.Context,
	request *bleve.SearchRequest,
) (*bleve.SearchResult, error) {
	result, err := probe.bleveIndexContract.SearchInContext(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("read search snapshot: %w", err)
	}
	probe.sizes = append(probe.sizes, request.Size)
	if len(probe.sizes) == 1 {
		probe.directory.documents[documentID(probe.added)] = probe.added
		if err := probe.index.Index(ctx, probe.added); err != nil {
			return nil, err
		}
	}
	if len(probe.sizes) == 2 {
		probe.directory.armed = true
	}
	return result, nil
}

func TestTextConditionSnapshotIgnoresWritesDuringExamination(t *testing.T) {
	for _, shards := range []int{1, diskShardCount} {
		t.Run(fmt.Sprintf("shards=%d", shards), func(t *testing.T) {
			checkTextConditionSnapshotWrites(t, shards)
		})
	}
}

func checkTextConditionSnapshotWrites(t *testing.T, shards int) {
	t.Helper()
	documents := make([]documentstore.Document, 600)
	for position := range documents {
		title := "shared observatory"
		if position < 3 {
			title = "shared observatory compass"
		}
		documents[position] = documentstore.Document{
			NormalizedURL: fmt.Sprintf("https://snapshot-test.invalid/%04d", position),
			Title:         title,
		}
	}
	directory := &snapshotWriteDirectory{fakeDocumentDirectory: newFakeDocumentDirectory(documents...)}
	index := newFilterDiskFixture(t, directory, documents, shards)
	directory.index = index
	directory.later = documentstore.Document{
		NormalizedURL: "https://snapshot-test.invalid/later",
		Title:         "shared observatory compass",
	}
	added := documentstore.Document{
		NormalizedURL: "https://snapshot-test.invalid/added",
		Title:         "shared observatory compass",
	}
	probe := &snapshotWriteProbe{
		bleveIndexContract: index.alias,
		index:              index,
		directory:          directory,
		added:              added,
	}
	index.alias = probe
	result, err := index.Search(t.Context(), SearchRequest{
		Query: "shared observatory", RequiredPhrases: []string{"observatory compass"},
		MaxResults: 10, WithFacets: true,
	})
	seen := make(map[string]bool, len(result.Results))
	for _, row := range result.Results {
		if seen[row.DocumentID] {
			t.Fatalf("duplicate document %q", row.DocumentID)
		}
		seen[row.DocumentID] = true
	}
	if err != nil || len(probe.sizes) != 2 || probe.sizes[0] != 256 ||
		probe.sizes[1] != completeDiskSearchMaximumHits || !directory.written ||
		len(result.Results) != 4 || result.Total != 4 || result.TotalLowerBound || result.Partial ||
		!seen[documentID(added)] || seen[documentID(directory.later)] {
		t.Fatalf("sizes=%v written=%t rows=%d total=%d lower=%t partial=%t added=%t later=%t error=%v",
			probe.sizes, directory.written, len(result.Results), result.Total, result.TotalLowerBound,
			result.Partial, seen[documentID(added)], seen[documentID(directory.later)], err)
	}
}

type snapshotReplacementProbe struct {
	bleveIndexContract
	index     *BleveDiskIndex
	directory *fakeDocumentDirectory
	deleted   string
	added     documentstore.Document
	calls     int
}

func (probe *snapshotReplacementProbe) SearchInContext(
	ctx context.Context,
	request *bleve.SearchRequest,
) (*bleve.SearchResult, error) {
	result, err := probe.bleveIndexContract.SearchInContext(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("read search snapshot: %w", err)
	}
	probe.calls++
	if probe.calls == 1 {
		probe.deleted = result.Hits[0].ID
		if err := probe.index.Delete(ctx, probe.deleted); err != nil {
			return nil, err
		}
		delete(probe.directory.documents, probe.deleted)
		probe.directory.documents[documentID(probe.added)] = probe.added
		if err := probe.index.Index(ctx, probe.added); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func TestTextConditionSnapshotReplacesFirstRows(t *testing.T) {
	for _, shards := range []int{1, diskShardCount} {
		t.Run(fmt.Sprintf("shards=%d", shards), func(t *testing.T) {
			documents := make([]documentstore.Document, 600)
			for position := range documents {
				documents[position] = documentstore.Document{
					NormalizedURL: fmt.Sprintf("https://snapshot-test.invalid/%04d", position),
					Title: "shared observatory compass", Language: "en",
				}
			}
			directory := newFakeDocumentDirectory(documents...)
			index := newFilterDiskFixture(t, directory, documents, shards)
			added := documentstore.Document{
				NormalizedURL: "https://snapshot-test.invalid/new",
				Title: "shared observatory compass", Language: "en",
			}
			probe := &snapshotReplacementProbe{
				bleveIndexContract: index.alias, index: index, directory: directory, added: added,
			}
			index.alias = probe
			result, err := index.Search(t.Context(), SearchRequest{
				Query: "shared observatory", RequiredPhrases: []string{"observatory compass"},
				MaxResults: 601, WithFacets: true,
			})
			seen := make(map[string]bool, len(result.Results))
			for _, row := range result.Results {
				if seen[row.DocumentID] {
					t.Fatalf("duplicate document %q", row.DocumentID)
				}
				seen[row.DocumentID] = true
			}
			if err != nil || probe.calls != 2 || len(result.Results) != 600 || result.Total != 600 ||
				result.Partial || result.TotalLowerBound || seen[probe.deleted] || !seen[documentID(added)] ||
				facetTermCounts(result.Facets, "language")["en"] != 600 {
				t.Fatalf("calls=%d rows=%d total=%d lower=%t partial=%t deleted=%t added=%t error=%v",
					probe.calls, len(result.Results), result.Total, result.TotalLowerBound,
					result.Partial, seen[probe.deleted], seen[documentID(added)], err)
			}
		})
	}
}

type snapshotBoundaryProbe struct {
	bleveIndexContract
	sizes       []int
	failed      int
	short       int
}

func (probe *snapshotBoundaryProbe) SearchInContext(
	ctx context.Context,
	request *bleve.SearchRequest,
) (*bleve.SearchResult, error) {
	result, err := probe.bleveIndexContract.SearchInContext(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("read search snapshot: %w", err)
	}
	probe.sizes = append(probe.sizes, request.Size)
	if len(probe.sizes) == probe.failed {
		result.Status = &bleve.SearchStatus{Total: 1, Failed: 1}
	}
	if len(probe.sizes) == probe.short && len(result.Hits) > 0 {
		result.Hits = result.Hits[:len(result.Hits)-1]
	}
	return result, nil
}

func TestTextConditionSnapshotRawBoundaries(t *testing.T) {
	for _, shards := range []int{1, diskShardCount} {
		for _, count := range []int{255, 256, 257, 299, 300, 301} {
			t.Run(fmt.Sprintf("shards=%d/count=%d", shards, count), func(t *testing.T) {
				documents := make([]documentstore.Document, count)
				for position := range documents {
					documents[position] = documentstore.Document{
						NormalizedURL: fmt.Sprintf("https://snapshot-test.invalid/%04d", position),
						Title: "shared observatory compass", Language: "en",
					}
				}
				index := newFilterDiskFixture(t, newFakeDocumentDirectory(documents...), documents, shards)
				probe := &snapshotBoundaryProbe{bleveIndexContract: index.alias}
				index.alias = probe
				result, _, err := index.searchTextConditionHitsWithin(t.Context(), SearchRequest{
					Query: "shared observatory", RequiredPhrases: []string{"observatory compass"},
					MaxResults: count + 1, WithFacets: true,
				}, count, 300)
				if err != nil || len(result.Results) != min(count, 300) || result.Total != min(count, 300) ||
					result.Partial != (count > 300) || result.TotalLowerBound != (count > 300) {
					t.Fatalf("sizes=%v rows=%d total=%d lower=%t partial=%t error=%v", probe.sizes,
						len(result.Results), result.Total, result.TotalLowerBound, result.Partial, err)
				}
				if count <= 256 && (len(probe.sizes) != 1 || probe.sizes[0] != 256) ||
					count > 256 && (len(probe.sizes) != 2 || probe.sizes[1] != 300) {
					t.Fatalf("request sizes=%v", probe.sizes)
				}
			})
		}
	}
}

func TestTextConditionSnapshotRejectsFailedAndShortRequests(t *testing.T) {
	for _, fault := range []string{"failed", "short"} {
		for _, call := range []int{1, 2} {
			t.Run(fmt.Sprintf("%s/request=%d", fault, call), func(t *testing.T) {
				index, _ := filterRowProgressIndex(t, 300)
				probe := &snapshotBoundaryProbe{bleveIndexContract: index.alias}
				if fault == "failed" {
					probe.failed = call
				} else {
					probe.short = call
				}
				index.alias = probe
				result, err := index.Search(t.Context(), filterRowProgressRequest(301))
				if !errors.Is(err, errIncompleteBleveSearch) || result.Total != 0 || len(result.Results) != 0 {
					t.Fatalf("sizes=%v rows=%d total=%d error=%v", probe.sizes, len(result.Results), result.Total, err)
				}
			})
		}
	}
}

func TestTextConditionSnapshotKeepsBalancedLiveRows(t *testing.T) {
	for _, shards := range []int{1, diskShardCount} {
		t.Run(fmt.Sprintf("shards=%d", shards), func(t *testing.T) {
			documents := make([]documentstore.Document, 600)
			for position := range documents {
				documents[position] = documentstore.Document{
					NormalizedURL: fmt.Sprintf("https://rows-test.invalid/%04d", position),
					Title: "other", ExtractedText: "amber lantern", Language: "en",
				}
			}
			directory := newFakeDocumentDirectory(documents...)
			index := newFilterDiskFixture(t, directory, documents, shards)
			probe := &balancedFilterRows{bleveIndexContract: index.alias, index: index, directory: directory}
			index.alias = probe
			result, err := index.Search(t.Context(), SearchRequest{
				Query: "amber lantern", Language: "en", MaxResults: 700, WithFacets: true,
			})
			seen := make(map[string]bool, len(result.Results))
			for _, row := range result.Results {
				if seen[row.DocumentID] {
					t.Fatalf("duplicate document %q", row.DocumentID)
				}
				seen[row.DocumentID] = true
			}
			if err != nil || probe.pages != 2 || probe.after == 0 ||
				probe.after > completeDiskSearchPageHits || !seen[probe.moved] ||
				len(result.Results) != 599 || result.Total != 599 || result.Partial || result.TotalLowerBound {
				t.Fatalf("pages=%d ranks=%d/%d moved=%t rows=%d total=%d lower=%t partial=%t error=%v",
					probe.pages, probe.before, probe.after, seen[probe.moved], len(result.Results),
					result.Total, result.TotalLowerBound, result.Partial, err)
			}
		})
	}
}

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
	directory := &snapshotWriteDirectory{
		fakeDocumentDirectory: newFakeDocumentDirectory(documents...),
	}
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
		t.Fatalf(
			"sizes=%v written=%t rows=%d total=%d lower=%t partial=%t added=%t later=%t error=%v",
			probe.sizes,
			directory.written,
			len(result.Results),
			result.Total,
			result.TotalLowerBound,
			result.Partial,
			seen[documentID(added)],
			seen[documentID(directory.later)],
			err,
		)
	}
}

type snapshotReplacementDirectory struct {
	*fakeDocumentDirectory
	read map[string]bool
}

func (directory *snapshotReplacementDirectory) Document(
	ctx context.Context,
	id string,
) (documentstore.Document, bool, error) {
	directory.read[id] = true
	return directory.fakeDocumentDirectory.Document(ctx, id)
}

type snapshotReplacementProbe struct {
	bleveIndexContract
	index     *BleveDiskIndex
	directory *snapshotReplacementDirectory
	deleted   string
	added     documentstore.Document
	examined  bool
	calls     int
}

func (probe *snapshotReplacementProbe) SearchInContext(
	ctx context.Context,
	request *bleve.SearchRequest,
) (*bleve.SearchResult, error) {
	probe.calls++
	if probe.calls == 2 {
		probe.examined = probe.directory.read[probe.deleted]
		if err := probe.index.Delete(ctx, probe.deleted); err != nil {
			return nil, err
		}
		delete(probe.directory.documents, probe.deleted)
		probe.directory.documents[documentID(probe.added)] = probe.added
		if err := probe.index.Index(ctx, probe.added); err != nil {
			return nil, err
		}
	}
	result, err := probe.bleveIndexContract.SearchInContext(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("read search snapshot: %w", err)
	}
	if probe.calls == 1 {
		probe.deleted = result.Hits[0].ID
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
					Title:         "shared observatory compass", Language: "en",
				}
			}
			directory := &snapshotReplacementDirectory{
				fakeDocumentDirectory: newFakeDocumentDirectory(documents...),
				read:                  make(map[string]bool),
			}
			index := newFilterDiskFixture(t, directory, documents, shards)
			added := documentstore.Document{
				NormalizedURL: "https://snapshot-test.invalid/new",
				Title:         "shared observatory compass", Language: "en",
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
			if err != nil || probe.calls != 2 || !probe.examined || len(result.Results) != 600 ||
				result.Total != 600 || result.Partial || result.TotalLowerBound || seen[probe.deleted] ||
				!seen[documentID(added)] || facetTermCounts(result.Facets, "language")["en"] != 600 {
				t.Fatalf(
					"calls=%d examined=%t rows=%d total=%d lower=%t partial=%t deleted=%t added=%t error=%v",
					probe.calls,
					probe.examined,
					len(result.Results),
					result.Total,
					result.TotalLowerBound,
					result.Partial,
					seen[probe.deleted],
					seen[documentID(added)],
					err,
				)
			}
		})
	}
}

type snapshotFallbackDirectory struct {
	*fakeDocumentDirectory
	phase  int
	stopAt int
	seen   int
	fail   error
}

func (directory *snapshotFallbackDirectory) Document(
	ctx context.Context,
	id string,
) (documentstore.Document, bool, error) {
	if directory.phase == 2 {
		directory.seen++
		if directory.seen == directory.stopAt {
			if directory.fail != nil {
				return documentstore.Document{}, false, directory.fail
			}
			<-ctx.Done()
			return documentstore.Document{}, false, fmt.Errorf(
				"load snapshot document: %w",
				ctx.Err(),
			)
		}
	}
	return directory.fakeDocumentDirectory.Document(ctx, id)
}

type snapshotFallbackProbe struct {
	bleveIndexContract
	directory *snapshotFallbackDirectory
	reorder   bool
	wait      bool
	calls     int
}

func (probe *snapshotFallbackProbe) SearchInContext(
	ctx context.Context,
	request *bleve.SearchRequest,
) (*bleve.SearchResult, error) {
	probe.calls++
	if probe.calls == 2 && probe.wait {
		<-ctx.Done()
		return nil, fmt.Errorf("read search snapshot: %w", ctx.Err())
	}
	result, err := probe.bleveIndexContract.SearchInContext(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("read search snapshot: %w", err)
	}
	if probe.calls == 1 {
		return probe.firstSnapshot(ctx, request)
	}
	if probe.calls == 2 {
		probe.directory.phase = 2
		if probe.reorder {
			orderFallbackSecondSnapshot(result)
		}
	}
	return result, nil
}

func (probe *snapshotFallbackProbe) firstSnapshot(
	ctx context.Context,
	request *bleve.SearchRequest,
) (*bleve.SearchResult, error) {
	full := *request
	full.Size = 300
	result, err := probe.bleveIndexContract.SearchInContext(ctx, &full)
	if err != nil {
		return nil, fmt.Errorf("read fallback fixture: %w", err)
	}
	targets := []string{
		"https://snapshot-test.invalid/0000",
		"https://snapshot-test.invalid/0001",
		"https://snapshot-test.invalid/0002",
	}
	ordered := make([]*search.DocumentMatch, 0, len(result.Hits))
	for _, id := range targets {
		for _, hit := range result.Hits {
			if hit.ID == id {
				ordered = append(ordered, hit)
			}
		}
	}
	for _, hit := range result.Hits {
		if hit.ID != targets[0] && hit.ID != targets[1] && hit.ID != targets[2] &&
			hit.ID != "https://snapshot-test.invalid/0299" {
			ordered = append(ordered, hit)
		}
	}
	result.Hits = ordered[:request.Size]
	return result, nil
}

func orderFallbackSecondSnapshot(result *bleve.SearchResult) {
	targets := []string{
		"https://snapshot-test.invalid/0299",
		"https://snapshot-test.invalid/0000",
		"https://snapshot-test.invalid/0001",
		"https://snapshot-test.invalid/0002",
	}
	for target, id := range targets {
		for position := target; position < len(result.Hits); position++ {
			if result.Hits[position].ID == id {
				result.Hits[target], result.Hits[position] = result.Hits[position], result.Hits[target]
				break
			}
		}
	}
}

func snapshotFallbackFixture(t *testing.T, stopAt int) (*BleveDiskIndex, *snapshotFallbackProbe) {
	t.Helper()
	documents := make([]documentstore.Document, 300)
	for position := range documents {
		title := "shared observatory"
		text := "other"
		if position < 3 || position == len(documents)-1 {
			text = "observatory compass"
		}
		if position == len(documents)-1 {
			title = "other"
			text = "shared observatory compass"
		}
		documents[position] = documentstore.Document{
			NormalizedURL: fmt.Sprintf("https://snapshot-test.invalid/%04d", position),
			Title:         title, ExtractedText: text,
		}
	}
	directory := &snapshotFallbackDirectory{
		fakeDocumentDirectory: newFakeDocumentDirectory(documents...), stopAt: stopAt,
	}
	index := newFilterDiskFixture(t, directory, documents, 1)
	probe := &snapshotFallbackProbe{bleveIndexContract: index.alias, directory: directory}
	index.alias = probe
	return index, probe
}

func TestTextConditionSnapshotKeepsFirstRowsWhenSecondRequestTimesOut(t *testing.T) {
	index, probe := snapshotFallbackFixture(t, 0)
	probe.wait = true
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	result, err := index.Search(ctx, SearchRequest{
		Query: "shared observatory", RequiredPhrases: []string{"observatory compass"},
		MaxResults: 5, WithFacets: true,
	})
	if err != nil || probe.calls != 2 || len(result.Results) != 3 || result.Total != 3 ||
		!result.Partial || !result.TotalLowerBound || len(result.Facets) != 0 {
		t.Fatalf("calls=%d rows=%d total=%d lower=%t partial=%t error=%v", probe.calls,
			len(result.Results), result.Total, result.TotalLowerBound, result.Partial, err)
	}
}

func TestTextConditionSnapshotStopsWhenFirstWindowEndsFull(t *testing.T) {
	documents := make([]documentstore.Document, 300)
	for position := range documents {
		title := "shared observatory"
		if position >= 253 {
			title = "shared observatory compass"
		}
		documents[position] = documentstore.Document{
			NormalizedURL: fmt.Sprintf("https://snapshot-test.invalid/%04d", position),
			Title:         title,
		}
	}
	index := newFilterDiskFixture(t, newFakeDocumentDirectory(documents...), documents, 1)
	probe := &snapshotFallbackProbe{bleveIndexContract: index.alias}
	index.alias = probe
	result, err := index.Search(t.Context(), SearchRequest{
		Query: "shared observatory", RequiredPhrases: []string{"observatory compass"},
		MaxResults: 3,
	})
	if err != nil || probe.calls != 1 || len(result.Results) != 3 || result.Total != 3 ||
		!result.TotalLowerBound || result.Partial || len(result.Facets) != 0 {
		t.Fatalf(
			"calls=%d rows=%d total=%d lower=%t partial=%t error=%v",
			probe.calls,
			len(result.Results),
			result.Total,
			result.TotalLowerBound,
			result.Partial,
			err,
		)
	}
}

func TestTextConditionSnapshotStopsWhenSecondWindowIsFull(t *testing.T) {
	index, probe := snapshotFallbackFixture(t, 0)
	probe.reorder = true
	result, err := index.Search(t.Context(), SearchRequest{
		Query: "shared observatory", RequiredPhrases: []string{"observatory compass"},
		MaxResults: 4,
	})
	if err != nil || probe.calls != 2 || len(result.Results) != 4 || result.Total != 4 ||
		!result.TotalLowerBound || result.Partial || len(result.Facets) != 0 || probe.directory.seen != 4 {
		t.Fatalf("calls=%d reads=%d rows=%d total=%d lower=%t partial=%t error=%v",
			probe.calls, probe.directory.seen, len(result.Results), result.Total,
			result.TotalLowerBound, result.Partial, err)
	}
}

func TestTextConditionSnapshotPropagatesSecondDocumentFailure(t *testing.T) {
	index, probe := snapshotFallbackFixture(t, 0)
	request := SearchRequest{
		Query: "shared observatory", RequiredPhrases: []string{"observatory compass"},
		MaxResults: 5, WithFacets: true,
	}
	control, err := index.Search(t.Context(), request)
	if err != nil || len(control.Results) != 4 || control.Total != 4 ||
		control.Partial || control.TotalLowerBound {
		t.Fatalf("control rows=%d total=%d lower=%t partial=%t error=%v",
			len(control.Results), control.Total, control.TotalLowerBound, control.Partial, err)
	}
	probe.calls, probe.directory.phase, probe.directory.seen = 0, 0, 0
	probe.directory.stopAt = 1
	failure := errors.New("synthetic document failure")
	probe.directory.fail = failure
	result, err := index.Search(t.Context(), request)
	if !errors.Is(err, failure) || probe.calls != 2 || len(result.Results) != 0 ||
		result.Total != 0 {
		t.Fatalf(
			"calls=%d rows=%d total=%d error=%v",
			probe.calls,
			len(result.Results),
			result.Total,
			err,
		)
	}
}

func TestTextConditionSnapshotKeepsLongerIncompleteRows(t *testing.T) {
	for _, tc := range []struct {
		name    string
		stopAt  int
		reorder bool
		rows    int
	}{
		{name: "first", stopAt: 2, rows: 3},
		{name: "second", stopAt: 300, rows: 4},
		{name: "tie", stopAt: 4, reorder: true, rows: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			index, probe := snapshotFallbackFixture(t, tc.stopAt)
			probe.reorder = tc.reorder
			ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
			defer cancel()
			result, err := index.Search(ctx, SearchRequest{
				Query: "shared observatory", RequiredPhrases: []string{"observatory compass"},
				MaxResults: 5, WithFacets: true,
			})
			seen := make(map[string]bool, len(result.Results))
			for _, row := range result.Results {
				seen[row.DocumentID] = true
			}
			last := "https://snapshot-test.invalid/0299"
			if err != nil || probe.calls != 2 || len(result.Results) != tc.rows ||
				result.Total != tc.rows || !result.Partial || !result.TotalLowerBound ||
				len(result.Facets) != 0 || seen[last] != (tc.name != "first") {
				t.Fatalf("calls=%d reads=%d rows=%d total=%d lower=%t partial=%t last=%t error=%v",
					probe.calls, probe.directory.seen, len(result.Results), result.Total,
					result.TotalLowerBound, result.Partial, seen[last], err)
			}
		})
	}
}

type snapshotBoundaryProbe struct {
	bleveIndexContract
	sizes  []int
	failed int
	short  int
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
				checkTextConditionSnapshotBoundary(t, shards, count)
			})
		}
	}
}

func checkTextConditionSnapshotBoundary(t *testing.T, shards, count int) {
	t.Helper()
	documents := make([]documentstore.Document, count)
	for position := range documents {
		documents[position] = documentstore.Document{
			NormalizedURL: fmt.Sprintf("https://snapshot-test.invalid/%04d", position),
			Title:         "shared observatory compass", Language: "en",
		}
	}
	index := newFilterDiskFixture(t, newFakeDocumentDirectory(documents...), documents, shards)
	probe := &snapshotBoundaryProbe{bleveIndexContract: index.alias}
	index.alias = probe
	result, _, err := index.searchBoundedHitsWithin(t.Context(), SearchRequest{
		Query: "shared observatory", RequiredPhrases: []string{"observatory compass"},
		MaxResults: count + 1, WithFacets: true,
	}, count, 300)
	if err != nil || len(result.Results) != min(count, 300) ||
		result.Total != min(count, 300) || result.Partial != (count > 300) ||
		result.TotalLowerBound != (count > 300) {
		t.Fatalf(
			"sizes=%v rows=%d total=%d lower=%t partial=%t error=%v",
			probe.sizes,
			len(result.Results),
			result.Total,
			result.TotalLowerBound,
			result.Partial,
			err,
		)
	}
	if count <= 256 && (len(probe.sizes) != 1 || probe.sizes[0] != 256) ||
		count > 256 && (len(probe.sizes) != 2 || probe.sizes[1] != 300) {
		t.Fatalf("request sizes=%v", probe.sizes)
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
				if !errors.Is(err, errIncompleteBleveSearch) || result.Total != 0 ||
					len(result.Results) != 0 {
					t.Fatalf(
						"sizes=%v rows=%d total=%d error=%v",
						probe.sizes,
						len(result.Results),
						result.Total,
						err,
					)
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
					Title:         "other", ExtractedText: "amber lantern", Language: "en",
				}
			}
			directory := newFakeDocumentDirectory(documents...)
			index := newFilterDiskFixture(t, directory, documents, shards)
			probe := &balancedFilterRows{
				bleveIndexContract: index.alias,
				index:              index,
				directory:          directory,
			}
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
				len(
					result.Results,
				) != 599 || result.Total != 599 || result.Partial || result.TotalLowerBound {
				t.Fatalf(
					"pages=%d ranks=%d/%d moved=%t rows=%d total=%d lower=%t partial=%t error=%v",
					probe.pages,
					probe.before,
					probe.after,
					seen[probe.moved],
					len(result.Results),
					result.Total,
					result.TotalLowerBound,
					result.Partial,
					err,
				)
			}
		})
	}
}

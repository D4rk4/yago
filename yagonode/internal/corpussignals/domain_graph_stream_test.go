package corpussignals

import (
	"fmt"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/boltvault"
	"github.com/D4rk4/yago/yagonode/internal/hostrank"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestDomainGraphRunChunksAndCleanup(t *testing.T) {
	storage, err := boltvault.Open(filepath.Join(t.TempDir(), "graph.db"), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	builder, err := repository.BeginDomainGraph(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for index := range graphRunEntries * 2 {
		if err := builder.AddPage(
			t.Context(),
			fmt.Sprintf("https://s-%d.example/", index),
			[]hostrank.Citation{{TargetURL: "https://target.test/", Confidence: 1}},
		); err != nil {
			t.Fatal(err)
		}
	}
	var before vault.BucketPage
	if err := storage.View(t.Context(), func(tx *vault.Txn) error {
		var readErr error
		before, readErr = tx.ReadBucketPage(graphRunBucket, nil, 100)
		if readErr != nil {
			return fmt.Errorf("read run chunks: %w", readErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(before.Entries) <= 2 {
		t.Fatalf("run chunks = %d", len(before.Entries))
	}
	for _, entry := range before.Entries {
		if len(entry.Value) > graphRunChunkEntries*10 {
			t.Fatalf("run chunk bytes = %d", len(entry.Value))
		}
	}
	graph, err := builder.Finish(t.Context())
	if err != nil || len(graph.Edges) != graphRunEntries*2 {
		t.Fatalf("merged edges = %d, error = %v", len(graph.Edges), err)
	}
	var after vault.BucketKeyPage
	if err := storage.View(t.Context(), func(tx *vault.Txn) error {
		var readErr error
		after, readErr = tx.ReadBucketKeyPage(graphRunBucket, nil, 1)
		if readErr != nil {
			return fmt.Errorf("read remaining run keys: %w", readErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(after.Keys) != 0 {
		t.Fatalf("temporary runs remain: %d", len(after.Keys))
	}
}

func TestDomainGraphMergeSaturatesVotesAcrossRuns(t *testing.T) {
	storage, err := boltvault.Open(filepath.Join(t.TempDir(), "graph.db"), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	builder, err := repository.BeginDomainGraph(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for page := range 12 {
		confidence := 0.4
		if page >= 7 {
			confidence = 1
		}
		if err := builder.AddPage(
			t.Context(),
			fmt.Sprintf("https://source.example/%d", page),
			[]hostrank.Citation{
				{TargetURL: "https://target.test/", Confidence: confidence},
			},
		); err != nil {
			t.Fatal(err)
		}
		if err := builder.flush(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	graph, err := builder.Finish(t.Context())
	if err != nil || len(graph.Edges) != 1 || graph.Edges[0].FullPages != 5 ||
		graph.Edges[0].WeakPages != 3 {
		t.Fatalf("merged votes = %#v, error = %v", graph.Edges, err)
	}
}

func TestDomainGraphRunRefusesMissingChunks(t *testing.T) {
	for _, missing := range []int{-1, 0, 1, 2} {
		t.Run(fmt.Sprintf("chunk-%d", missing), func(t *testing.T) {
			assertGraphRunMissingChunk(t, missing)
		})
	}
}

func assertGraphRunMissingChunk(t *testing.T, missing int) {
	t.Helper()
	storage, err := boltvault.Open(filepath.Join(t.TempDir(), "graph.db"), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	builder, err := repository.BeginDomainGraph(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for index := range graphRunChunkEntries*2 + 1 {
		if err := builder.AddPage(
			t.Context(),
			fmt.Sprintf("https://s-%d.example/", index),
			[]hostrank.Citation{
				{TargetURL: "https://target.test/", Confidence: 1},
			},
		); err != nil {
			t.Fatal(err)
		}
	}
	if err := builder.flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if missing >= 0 {
		if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
			if _, err := repository.runs.Delete(tx, graphRunKey(0, missing)); err != nil {
				return fmt.Errorf("delete run chunk: %w", err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	graph, err := builder.Finish(t.Context())
	if missing >= 0 {
		if err == nil {
			t.Fatalf("accepted run without chunk %d: %d edges", missing, len(graph.Edges))
		}
	} else if err != nil || len(graph.Edges) != graphRunChunkEntries*2+1 {
		t.Fatalf("intact run has %d edges, error %v", len(graph.Edges), err)
	}
}

func TestDomainGraphEdgeLimitCountsDistinctDroppedEdgesAcrossRuns(t *testing.T) {
	storage, err := boltvault.Open(filepath.Join(t.TempDir(), "graph.db"), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	builder, err := repository.BeginDomainGraph(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	builder.limits.edges = 1
	for index, page := range []string{"first", "second", "third"} {
		citations := []hostrank.Citation{
			{TargetURL: "https://a.test/", Confidence: 1},
			{TargetURL: "https://b.test/", Confidence: 1},
		}
		if index == 0 {
			citations = append(citations, hostrank.Citation{
				TargetURL: "https://c.test/", Confidence: 1,
			})
		}
		if err := builder.AddPage(
			t.Context(),
			"https://source.example/"+page,
			citations,
		); err != nil {
			t.Fatal(err)
		}
		if err := builder.flush(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	graph, err := builder.Finish(t.Context())
	if err != nil || !reflect.DeepEqual(graph.Domains, []string{"a.test", "source.example"}) ||
		len(graph.Edges) != 1 || graph.Edges[0].FullPages != 3 || builder.Drops().Edges != 2 {
		t.Fatalf("bounded graph = %#v, drops = %#v, error = %v", graph, builder.Drops(), err)
	}
}

func TestDomainGraphEdgeLimitRemovesUnusedDomains(t *testing.T) {
	storage, err := boltvault.Open(filepath.Join(t.TempDir(), "graph.db"), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	builder, err := repository.BeginDomainGraph(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	builder.limits.edges = 1
	if err := builder.AddPage(
		t.Context(),
		"https://source.example/",
		[]hostrank.Citation{
			{TargetURL: "https://a.test/", Confidence: 1},
			{TargetURL: "https://b.test/", Confidence: 1},
		},
	); err != nil {
		t.Fatal(err)
	}
	graph, err := builder.Finish(t.Context())
	if err != nil || !reflect.DeepEqual(graph.Domains, []string{"a.test", "source.example"}) ||
		len(graph.Edges) != 1 ||
		builder.Drops().Edges != 1 {
		t.Fatalf("bounded graph = %#v, drops = %#v, error = %v", graph, builder.Drops(), err)
	}
}

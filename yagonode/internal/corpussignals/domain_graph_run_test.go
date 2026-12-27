package corpussignals

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/boltvault"
	"github.com/D4rk4/yago/yagonode/internal/hostrank"
)

func TestDomainGraphRunsAggregateAndRecover(t *testing.T) {
	path := filepath.Join(t.TempDir(), "graph.db")
	storage, err := boltvault.Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	builder, err := repository.BeginDomainGraph(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for range 10 {
		if err := builder.AddPage(t.Context(), "https://source.example/page", []hostrank.Citation{{
			TargetURL: "https://target.test/", Confidence: 0.4,
		}, {TargetURL: "https://target.test/other", Confidence: 1}}); err != nil {
			t.Fatal(err)
		}
	}
	for range 10 {
		if err := builder.AddPage(t.Context(), "https://other.example/page", []hostrank.Citation{{
			TargetURL: "https://target.test/", Confidence: 0.4,
		}}); err != nil {
			t.Fatal(err)
		}
	}
	graph, err := builder.Finish(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(graph.Domains, []string{"source.example", "target.test", "other.example"}) ||
		len(graph.Edges) != 2 || graph.Edges[0].FullPages != 8 || graph.Edges[0].WeakPages != 0 ||
		graph.Edges[1].FullPages != 0 || graph.Edges[1].WeakPages != 8 {
		t.Fatalf("graph = %#v", graph)
	}
	checkpoint := validCheckpoint()
	checkpoint.Graph = graph
	checkpoint.Authority = hostrank.AuthorityTable{}
	for _, domain := range graph.Domains {
		checkpoint.Authority[domain] = hostrank.AuthorityEvidence{Score: 0.5, Confidence: 0.5}
	}
	if err := repository.Replace(t.Context(), checkpoint); err != nil {
		t.Fatal(err)
	}
	if err := storage.Close(); err != nil {
		t.Fatal(err)
	}
	storage, err = boltvault.Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	repository, err = Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	loaded, found, err := repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(loaded.Graph, graph) {
		t.Fatalf("reopened graph = %#v, %t, %v", loaded.Graph, found, err)
	}
}

func TestDomainGraphRunsMergeAcrossFlushes(t *testing.T) {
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
	for index := range graphRunEntries + 100 {
		if err := builder.AddPage(t.Context(), fmt.Sprintf("https://s-%d.example/", index), []hostrank.Citation{{TargetURL: "https://target.test/", Confidence: 1}}); err != nil {
			t.Fatal(err)
		}
	}
	graph, err := builder.Finish(t.Context())
	if err != nil || len(graph.Edges) != graphRunEntries+100 {
		t.Fatalf("merged graph edges = %d, %v", len(graph.Edges), err)
	}
	for index := 1; index < len(graph.Edges); index++ {
		if !edgeBefore(graph.Edges[index-1], graph.Edges[index]) {
			t.Fatalf("graph edges out of order at %d", index)
		}
	}
}

func TestDomainGraphCanceledBuildPreservesCheckpoint(t *testing.T) {
	storage, err := boltvault.Open(filepath.Join(t.TempDir(), "graph.db"), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	want := validCheckpoint()
	if err := repository.Replace(t.Context(), want); err != nil {
		t.Fatal(err)
	}
	builder, err := repository.BeginDomainGraph(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := builder.Finish(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled build error = %v", err)
	}
	got, found, err := repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(got, want) {
		t.Fatalf("checkpoint after cancellation = %#v, %t, %v", got, found, err)
	}
}

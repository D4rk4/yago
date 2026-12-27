package corpussignals

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/boltvault"
	"github.com/D4rk4/yago/yagonode/internal/hostrank"
	"github.com/D4rk4/yago/yagonode/internal/vault"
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
	for page := range 10 {
		if err := builder.AddPage(
			t.Context(),
			fmt.Sprintf("https://source.example/%d", page),
			[]hostrank.Citation{{
				TargetURL: "https://target.test/", Confidence: 0.4,
			}, {TargetURL: "https://target.test/other", Confidence: 1}},
		); err != nil {
			t.Fatal(err)
		}
	}
	for page := range 10 {
		if err := builder.AddPage(
			t.Context(),
			fmt.Sprintf("https://other.example/%d", page),
			[]hostrank.Citation{{
				TargetURL: "https://target.test/", Confidence: 0.4,
			}},
		); err != nil {
			t.Fatal(err)
		}
	}
	graph, err := builder.Finish(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	expectedDomains := []string{"other.example", "source.example", "target.test"}
	if !reflect.DeepEqual(graph.Domains, expectedDomains) ||
		len(graph.Edges) != 2 ||
		graph.Edges[0].Source != 0 || graph.Edges[0].Target != 2 ||
		graph.Edges[0].FullPages != 0 || graph.Edges[0].WeakPages != 8 ||
		graph.Edges[1].Source != 1 || graph.Edges[1].Target != 2 ||
		graph.Edges[1].FullPages != 8 || graph.Edges[1].WeakPages != 0 {
		t.Fatalf("graph = %#v", graph)
	}
	checkpoint := validCheckpoint()
	checkpoint.Graph = graph
	values := make(map[string]hostrank.AuthorityEvidence, len(graph.Domains))
	for _, domain := range graph.Domains {
		values[domain] = hostrank.AuthorityEvidence{Score: 0.5, Confidence: 0.5}
	}
	checkpoint.Authority = authorityFixture(values)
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
		if err := builder.AddPage(
			t.Context(),
			fmt.Sprintf("https://s-%d.example/", index),
			[]hostrank.Citation{{TargetURL: "https://target.test/", Confidence: 1}},
		); err != nil {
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

func TestDomainGraphBoundsAndInvalidEvidence(t *testing.T) {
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
	citations := []hostrank.Citation{
		{TargetURL: "https://source.example/internal", Confidence: 1},
		{TargetURL: "https://nan.test/", Confidence: math.NaN()},
		{TargetURL: "https://invalid.test/", Confidence: -1},
		{TargetURL: "https://valid.test/", Confidence: 1},
	}
	if err := builder.AddPage(t.Context(), "https://source.example/", citations); err != nil {
		t.Fatal(err)
	}
	graph, err := builder.Finish(t.Context())
	if err != nil || len(graph.Edges) != 1 {
		t.Fatalf("valid edges = %d, %v", len(graph.Edges), err)
	}
	builder.votes = maximumGraphVotes
	if err := builder.AddPage(
		t.Context(),
		"https://source.example/",
		citations,
	); err != nil ||
		builder.Drops().Votes != 1 {
		t.Fatalf("vote limit result = %#v, %v", builder.Drops(), err)
	}
	builder.votes = maximumGraphVotes - 1
	if err := builder.AddPage(
		t.Context(),
		"https://source.example/",
		citations,
	); err != nil ||
		builder.votes != maximumGraphVotes {
		t.Fatalf("last vote was refused: %v", err)
	}
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		return repository.runs.Put(tx, graphRunKey(0, 0), []byte{1})
	}); err != nil {
		t.Fatal(err)
	}
	if err := builder.readRunChunk(t.Context(), &graphRunCursor{}); err == nil {
		t.Fatal("malformed run was accepted")
	}
}

func TestDomainGraphEvidenceLimitsAndConfidence(t *testing.T) {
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
	validDomain := strings.Repeat("a", maximumCheckpointDomainBytes-5) + ".test"
	rejectedDomain := "b" + validDomain
	validSource := "https://source.example/" + strings.Repeat(
		"s",
		maximumCheckpointURLBytes-len("https://source.example/"),
	)
	validTarget := "https://target.test/" + strings.Repeat(
		"t",
		maximumCheckpointURLBytes-len("https://target.test/"),
	)
	for _, source := range []string{"", "https://" + rejectedDomain + "/", validSource + "x"} {
		if err := builder.AddPage(
			t.Context(),
			source,
			[]hostrank.Citation{{TargetURL: validTarget, Confidence: 1}},
		); err != nil {
			t.Fatal(err)
		}
	}
	if err := builder.AddPage(t.Context(), validSource, []hostrank.Citation{
		{TargetURL: validTarget, Confidence: 1},
		{TargetURL: validTarget + "x", Confidence: 1},
		{TargetURL: "https://" + validDomain + "/", Confidence: 1},
		{TargetURL: "https://" + rejectedDomain + "/", Confidence: 1},
		{TargetURL: "https://zero.test/", Confidence: 0},
		{TargetURL: "https://infinite.test/", Confidence: math.Inf(1)},
	}); err != nil {
		t.Fatal(err)
	}
	addMixedConfidencePages(t, builder)
	graph, err := builder.Finish(t.Context())
	if err != nil || len(graph.Edges) != 3 || len(graph.Domains) != 5 {
		t.Fatalf("evidence graph = %#v, %v", graph, err)
	}
	for _, edge := range graph.Edges {
		if graph.Domains[edge.Source] == "mixed.example" &&
			graph.Domains[edge.Target] == "mixed.test" {
			if edge.FullPages != 5 || edge.WeakPages != 3 {
				t.Fatalf("mixed confidence edge = %#v", edge)
			}
			return
		}
	}
	t.Fatal("mixed confidence edge is missing")
}

func addMixedConfidencePages(t *testing.T, builder *DomainGraphBuilder) {
	t.Helper()
	for page := range 12 {
		confidence := 0.4
		if page < 5 {
			confidence = 1
		}
		if err := builder.AddPage(
			t.Context(),
			fmt.Sprintf("https://mixed.example/%d", page),
			[]hostrank.Citation{{TargetURL: "https://mixed.test/", Confidence: confidence}},
		); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDomainGraphAdmitsMaximumSourceDomainLength(t *testing.T) {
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
	domain := strings.Repeat("a", maximumCheckpointDomainBytes-5) + ".test"
	citation := []hostrank.Citation{{TargetURL: "https://target.test/", Confidence: 1}}
	if err := builder.AddPage(t.Context(), "https://"+domain+"/", citation); err != nil {
		t.Fatal(err)
	}
	if err := builder.AddPage(t.Context(), "https://b"+domain+"/", citation); err != nil {
		t.Fatal(err)
	}
	graph, err := builder.Finish(t.Context())
	if err != nil || len(graph.Edges) != 1 ||
		!reflect.DeepEqual(graph.Domains, []string{domain, "target.test"}) {
		t.Fatalf("source domain graph = %#v, %v", graph, err)
	}
}

func TestDomainGraphPageTargetRejectsNegativeInfinity(t *testing.T) {
	builder := &DomainGraphBuilder{limits: graphLimits{pageTargets: 2}}
	targets, ordered := builder.pageTargets("source.example", []hostrank.Citation{
		{TargetURL: "https://valid.test/", Confidence: 1},
		{TargetURL: "https://infinite.test/", Confidence: math.Inf(-1)},
	})
	if len(targets) != 1 || len(ordered) != 1 || ordered[0] != "valid.test" {
		t.Fatalf("page targets = %#v, %#v", targets, ordered)
	}
}

func TestDomainGraphEdgeOrderIsStrict(t *testing.T) {
	left := hostrank.DomainEdge{Source: 1, Target: 2}
	if edgeBefore(left, left) {
		t.Fatal("an edge precedes itself")
	}
	if !edgeBefore(left, hostrank.DomainEdge{Source: 1, Target: 3}) ||
		edgeBefore(hostrank.DomainEdge{Source: 1, Target: 3}, left) ||
		!edgeBefore(left, hostrank.DomainEdge{Source: 2, Target: 0}) ||
		edgeBefore(hostrank.DomainEdge{Source: 2, Target: 0}, left) {
		t.Fatal("edge ordering is invalid")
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

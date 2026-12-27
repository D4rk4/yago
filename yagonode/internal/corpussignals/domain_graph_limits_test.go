package corpussignals

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/boltvault"
	"github.com/D4rk4/yago/yagonode/internal/hostrank"
)

func TestDomainGraphLimitsRetainBoundedEvidence(t *testing.T) {
	storage, err := boltvault.Open(t.TempDir()+"/signals.db", 0)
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
	builder.limits = graphLimits{domains: 3, edges: 1, votes: 4, pageTargets: 2}
	page := []hostrank.Citation{
		{TargetURL: "https://c.test/", Confidence: 1},
		{TargetURL: "https://b.test/", Confidence: 1},
		{TargetURL: "https://a.test/", Confidence: 1},
	}
	if err := builder.AddPage(t.Context(), "https://source.example/one", page); err != nil {
		t.Fatal(err)
	}
	if err := builder.AddPage(
		t.Context(),
		"https://source.example/two",
		[]hostrank.Citation{
			{TargetURL: "https://a.test/", Confidence: 1},
			{TargetURL: "https://d.test/", Confidence: 1},
		},
	); err != nil {
		t.Fatal(err)
	}
	if err := builder.AddPage(
		t.Context(),
		"https://source.example/three",
		[]hostrank.Citation{{TargetURL: "https://a.test/", Confidence: 1}},
	); err != nil {
		t.Fatal(err)
	}
	if err := builder.AddPage(
		t.Context(),
		"https://source.example/four",
		[]hostrank.Citation{{TargetURL: "https://a.test/", Confidence: 1}},
	); err != nil {
		t.Fatal(err)
	}
	graph, err := builder.Finish(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(graph.Domains, []string{"source.example", "a.test"}) ||
		len(graph.Edges) != 1 ||
		graph.Edges[0].FullPages != 3 {
		t.Fatalf("bounded graph = %#v", graph)
	}
	want := DomainGraphDrops{PageTargets: 1, Domains: 1, Votes: 1, Edges: 1}
	if got := builder.Drops(); got != want {
		t.Fatalf("drops = %#v, want %#v", got, want)
	}
}

func TestDomainGraphLimitAdmitsAndRefuses(t *testing.T) {
	cases := []struct {
		name   string
		limits graphLimits
		want   DomainGraphDrops
		edges  int
	}{
		{
			"within",
			graphLimits{domains: 3, edges: 2, votes: 2, pageTargets: 2},
			DomainGraphDrops{},
			2,
		},
		{
			"domains",
			graphLimits{domains: 2, edges: 2, votes: 2, pageTargets: 2},
			DomainGraphDrops{Domains: 1},
			1,
		},
		{
			"edges",
			graphLimits{domains: 3, edges: 1, votes: 2, pageTargets: 2},
			DomainGraphDrops{Edges: 1},
			1,
		},
		{
			"votes",
			graphLimits{domains: 3, edges: 2, votes: 1, pageTargets: 2},
			DomainGraphDrops{Votes: 1},
			1,
		},
		{
			"page targets",
			graphLimits{domains: 3, edges: 2, votes: 2, pageTargets: 1},
			DomainGraphDrops{PageTargets: 1},
			1,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			storage, err := boltvault.Open(t.TempDir()+"/signals.db", 0)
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
			builder.limits = testCase.limits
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
			if err != nil || len(graph.Edges) != testCase.edges ||
				builder.Drops() != testCase.want {
				t.Fatalf("graph = %#v, drops = %#v, error = %v", graph, builder.Drops(), err)
			}
		})
	}
}

func TestDomainGraphPageTargetSelectionIsOrderIndependent(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		storage, err := boltvault.Open(t.TempDir()+"/signals.db", 0)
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
		builder.limits = graphLimits{domains: 10, edges: 10, votes: 10, pageTargets: 2}
		citations := make([]hostrank.Citation, 3)
		for index := range citations {
			target := index
			if reverse {
				target = len(citations) - 1 - index
			}
			citations[index] = hostrank.Citation{
				TargetURL:  fmt.Sprintf("https://%c.test/", 'a'+target),
				Confidence: 1,
			}
		}
		if err := builder.AddPage(t.Context(), "https://source.example/", citations); err != nil {
			t.Fatal(err)
		}
		graph, err := builder.Finish(t.Context())
		if err != nil ||
			!reflect.DeepEqual(graph.Domains, []string{"source.example", "a.test", "b.test"}) ||
			builder.Drops().PageTargets != 1 {
			t.Fatalf("ordered graph = %#v, drops = %#v, error = %v", graph, builder.Drops(), err)
		}
		if err := storage.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

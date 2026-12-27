package hostrank

import (
	"context"
	"errors"
	"math"
	"testing"
)

func TestGraphAuthorityMatchesExactVotes(t *testing.T) {
	graph := DomainGraph{
		Domains: []string{"a.example", "b.example", "c.example"},
		Edges: []DomainEdge{
			{Source: 0, Target: 1, FullPages: 2, WeakPages: 1},
			{Source: 0, Target: 2, FullPages: 1},
			{Source: 1, Target: 2, WeakPages: 2},
		},
	}
	votes := map[string]map[string]map[string]float64{
		"b.example": {"a.example": {"1": 1, "2": 1, "3": 0.4}},
		"c.example": {"a.example": {"1": 1}, "b.example": {"1": 0.4, "2": 0.4}},
	}
	options := DomainOptions{TrustedDomains: []string{"a.example"}, TrustBlend: 0.3}
	weighted := weightedGraphFromVotes(votes)
	teleport := domainTeleport(weighted.domains, options)
	rank := teleport
	for range iterationCount {
		rank = weighted.propagate(rank, teleport)
	}
	want, err := normalizeDomainAuthority(rank, weighted.confidence)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ComputeGraphAuthority(t.Context(), graph, options)
	if err != nil {
		t.Fatal(err)
	}
	assertAuthorityParity(t, got, want)
}

func TestGraphAuthorityMatchesUntruncatedSample(t *testing.T) {
	citations := []Citation{
		{SourceURL: "https://a.example/one", TargetURL: "https://b.example/", Confidence: 1},
		{SourceURL: "https://a.example/two", TargetURL: "https://b.example/", Confidence: 0.4},
		{SourceURL: "https://a.example/one", TargetURL: "https://c.example/", Confidence: 0.4},
		{SourceURL: "https://b.example/one", TargetURL: "https://c.example/", Confidence: 1},
	}
	graph := DomainGraph{
		Domains: []string{"a.example", "b.example", "c.example"},
		Edges: []DomainEdge{
			{Source: 0, Target: 1, FullPages: 1, WeakPages: 1},
			{Source: 0, Target: 2, WeakPages: 1},
			{Source: 1, Target: 2, FullPages: 1},
		},
	}
	for _, options := range []DomainOptions{{}, {TrustedDomains: []string{"a.example"}, TrustBlend: 0.3}, {TrustedDomains: []string{"missing.example"}, TrustBlend: 1}} {
		want, err := ComputeDomainAuthority(t.Context(), citations, options)
		if err != nil {
			t.Fatal(err)
		}
		got, err := ComputeGraphAuthority(t.Context(), graph, options)
		if err != nil || got.Len() != want.Len() {
			t.Fatalf("graph authority = %#v, %v", got, err)
		}
		assertAuthorityParity(t, got, want)
	}
}

func assertAuthorityParity(t *testing.T, got, want AuthorityTable) {
	t.Helper()
	want.Each(func(domain string, expected AuthorityEvidence) {
		actual, found := got.Lookup(domain)
		if !found || math.Abs(actual.Score-expected.Score) > 1e-12 ||
			math.Abs(actual.Confidence-expected.Confidence) > 1e-12 {
			t.Fatalf("authority %q = %#v, want %#v", domain, actual, expected)
		}
	})
}

func TestGraphAuthorityStopsDuringPropagation(t *testing.T) {
	graph := DomainGraph{
		Domains: []string{"a.example", "b.example"},
		Edges:   []DomainEdge{{Source: 0, Target: 1, FullPages: 1}},
	}
	for _, checks := range []int{1, 3, 4} {
		ctx := &authorityContext{Context: t.Context(), remaining: checks}
		table, err := ComputeGraphAuthority(ctx, graph, DomainOptions{})
		if !errors.Is(err, context.Canceled) || table != nil {
			t.Fatalf("authority after %d checks = %#v, %v", checks, table, err)
		}
	}
}

func TestGraphAuthorityRejectsInvalidAndCanceledInput(t *testing.T) {
	valid := DomainGraph{
		Domains: []string{"a.example", "b.example"},
		Edges:   []DomainEdge{{Source: 0, Target: 1, FullPages: 1}},
	}
	if table, err := ComputeGraphAuthority(
		t.Context(),
		valid,
		DomainOptions{},
	); err != nil ||
		table.Len() != 2 {
		t.Fatalf("valid graph = %#v, %v", table, err)
	}
	for _, domains := range [][]string{{"b.example", "a.example"}, {"a.example", "a.example"}} {
		invalid := valid
		invalid.Domains = domains
		if _, err := ComputeGraphAuthority(t.Context(), invalid, DomainOptions{}); err == nil {
			t.Fatalf("unordered graph domains were accepted: %v", domains)
		}
	}
	invalid := valid
	invalid.Edges = []DomainEdge{{Source: 0, Target: 2, FullPages: 1}}
	if _, err := ComputeGraphAuthority(t.Context(), invalid, DomainOptions{}); err == nil {
		t.Fatal("invalid edge was accepted")
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := ComputeGraphAuthority(canceled, valid, DomainOptions{}); err == nil {
		t.Fatal("canceled calculation succeeded")
	}
	var absent context.Context
	if _, err := ComputeGraphAuthority(absent, valid, DomainOptions{}); err == nil {
		t.Fatal("nil context was accepted")
	}
	if _, err := ComputeGraphAuthority(
		t.Context(),
		valid,
		DomainOptions{TrustBlend: 2},
	); err == nil {
		t.Fatal("invalid trust blend was accepted")
	}
	if _, err := ComputeGraphAuthority(
		t.Context(),
		valid,
		DomainOptions{TrustedDomains: make([]string, maximumTrustedDomains+1)},
	); err == nil {
		t.Fatal("excess trusted domains were accepted")
	}
	if _, err := ComputeGraphAuthority(
		t.Context(),
		valid,
		DomainOptions{TrustedDomains: make([]string, maximumTrustedDomains)},
	); err != nil {
		t.Fatalf("trusted domains at limit were refused: %v", err)
	}
	if table, err := ComputeGraphAuthority(
		t.Context(),
		DomainGraph{},
		DomainOptions{},
	); err != nil ||
		table.Len() != 0 {
		t.Fatalf("empty graph = %#v, %v", table, err)
	}
}

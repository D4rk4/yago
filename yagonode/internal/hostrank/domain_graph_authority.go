package hostrank

import (
	"context"
	"fmt"
	"math"
)

func ComputeGraphAuthority(ctx context.Context, graph DomainGraph, options DomainOptions) (AuthorityTable, error) {
	if ctx == nil {
		return nil, fmt.Errorf("domain authority context must not be nil")
	}
	if math.IsNaN(options.TrustBlend) || math.IsInf(options.TrustBlend, 0) || options.TrustBlend < 0 || options.TrustBlend > 1 {
		return nil, fmt.Errorf("domain authority trust blend must be within zero and one")
	}
	if len(options.TrustedDomains) > maximumTrustedDomains {
		return nil, fmt.Errorf("domain authority trusted domains exceed %d", maximumTrustedDomains)
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("compute domain authority: %w", err)
	}
	if len(graph.Domains) == 0 {
		return AuthorityTable{}, nil
	}
	teleportByDomain := domainTeleport(graph.Domains, options)
	teleport := make([]float64, len(graph.Domains))
	rank := make([]float64, len(graph.Domains))
	next := make([]float64, len(graph.Domains))
	outgoing := make([]float64, len(graph.Domains))
	confidence := make([]float64, len(graph.Domains))
	quality := make([]float64, len(graph.Domains))
	incoming := make([]int, len(graph.Domains))
	weights := make([]float64, len(graph.Edges))
	for index, domain := range graph.Domains {
		teleport[index] = teleportByDomain[domain]
		rank[index] = teleport[index]
	}
	for index, edge := range graph.Edges {
		if index%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, fmt.Errorf("build domain authority graph: %w", err)
			}
		}
		if int(edge.Source) >= len(graph.Domains) || int(edge.Target) >= len(graph.Domains) || edge.Source == edge.Target || edge.FullPages == 0 && edge.WeakPages == 0 || int(edge.FullPages)+int(edge.WeakPages) > MaximumSourcePagesPerDomain {
			return nil, fmt.Errorf("invalid domain authority edge")
		}
		sum := float64(edge.FullPages) + 0.4*float64(edge.WeakPages)
		weight := math.Log2(1 + sum)
		weights[index] = weight
		outgoing[edge.Source] += weight
		quality[edge.Target] += sum / float64(int(edge.FullPages)+int(edge.WeakPages))
		incoming[edge.Target]++
	}
	for index, sources := range incoming {
		if sources > 0 {
			confidence[index] = (1 - math.Exp(-float64(sources)/3)) * quality[index] / float64(sources)
		}
	}
	for iteration := 0; iteration < iterationCount; iteration++ {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("compute domain authority: %w", err)
		}
		dangling := 0.0
		for index, weight := range outgoing {
			if weight == 0 {
				dangling += rank[index]
			}
		}
		for index := range next {
			next[index] = (1-dampingFactor)*teleport[index] + dampingFactor*dangling*teleport[index]
		}
		for index, edge := range graph.Edges {
			if index%16384 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, fmt.Errorf("compute domain authority: %w", err)
				}
			}
			next[edge.Target] += dampingFactor * rank[edge.Source] * weights[index] / outgoing[edge.Source]
		}
		rank, next = next, rank
	}
	highest := 0.0
	for _, value := range rank {
		highest = max(highest, value)
	}
	table := make(AuthorityTable, len(graph.Domains))
	for index, domain := range graph.Domains {
		table[domain] = AuthorityEvidence{Score: rank[index] / highest, Confidence: min(1, max(0, confidence[index]))}
	}
	return table, nil
}

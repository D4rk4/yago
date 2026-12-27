package hostrank

import (
	"context"
	"fmt"
	"math"
)

func ComputeGraphAuthority(
	ctx context.Context,
	graph DomainGraph,
	options DomainOptions,
) (AuthorityTable, error) {
	if err := validateGraphAuthorityInput(ctx, options); err != nil {
		return nil, err
	}
	if len(graph.Domains) == 0 {
		return NewSortedAuthorityTable(nil, nil)
	}
	teleport := graphTeleport(graph.Domains, options)
	rank := make([]float64, len(graph.Domains))
	next := make([]float64, len(graph.Domains))
	confidence := make([]float64, len(graph.Domains))
	quality := make([]float64, len(graph.Domains))
	incoming := make([]int, len(graph.Domains))
	weights := graphWeights{
		edges:    make([]float64, len(graph.Edges)),
		outgoing: make([]float64, len(graph.Domains)),
	}
	copy(rank, teleport)
	if err := prepareGraphWeights(ctx, graph, weights, quality, incoming); err != nil {
		return nil, err
	}
	for index, sources := range incoming {
		if sources > 0 {
			confidence[index] = (1 - math.Exp(-float64(sources)/3)) * quality[index] / float64(
				sources,
			)
		}
	}
	rank, err := propagateGraphRank(
		ctx,
		graph.Edges,
		weights,
		graphRank{teleport: teleport, current: rank, next: next},
	)
	if err != nil {
		return nil, err
	}
	highest := 0.0
	for _, value := range rank {
		highest = max(highest, value)
	}
	evidence := make([]AuthorityEvidence, len(graph.Domains))
	for index := range graph.Domains {
		evidence[index] = AuthorityEvidence{
			Score:      rank[index] / highest,
			Confidence: min(1, max(0, confidence[index])),
		}
	}
	return NewSortedAuthorityTable(graph.Domains, evidence)
}

func validateGraphAuthorityInput(ctx context.Context, options DomainOptions) error {
	if ctx == nil {
		return fmt.Errorf("domain authority context must not be nil")
	}
	if math.IsNaN(options.TrustBlend) || math.IsInf(options.TrustBlend, 0) ||
		options.TrustBlend < 0 || options.TrustBlend > 1 {
		return fmt.Errorf("domain authority trust blend must be within zero and one")
	}
	if len(options.TrustedDomains) > maximumTrustedDomains {
		return fmt.Errorf("domain authority trusted domains exceed %d", maximumTrustedDomains)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("compute domain authority: %w", err)
	}
	return nil
}

type graphWeights struct {
	edges    []float64
	outgoing []float64
}

func prepareGraphWeights(
	ctx context.Context,
	graph DomainGraph,
	weights graphWeights,
	quality []float64,
	incoming []int,
) error {
	for index, edge := range graph.Edges {
		if index%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return fmt.Errorf("build domain authority graph: %w", err)
			}
		}
		if !validAuthorityEdge(edge, len(graph.Domains)) {
			return fmt.Errorf("invalid domain authority edge")
		}
		sum := float64(edge.FullPages) + 0.4*float64(edge.WeakPages)
		weight := math.Log2(1 + sum)
		weights.edges[index] = weight
		weights.outgoing[edge.Source] += weight
		quality[edge.Target] += sum / float64(int(edge.FullPages)+int(edge.WeakPages))
		incoming[edge.Target]++
	}
	return nil
}

func validAuthorityEdge(edge DomainEdge, domains int) bool {
	return int(edge.Source) < domains && int(edge.Target) < domains && edge.Source != edge.Target &&
		(edge.FullPages != 0 || edge.WeakPages != 0) &&
		int(edge.FullPages)+int(edge.WeakPages) <= MaximumSourcePagesPerDomain
}

type graphRank struct {
	teleport []float64
	current  []float64
	next     []float64
}

func propagateGraphRank(
	ctx context.Context,
	edges []DomainEdge,
	weights graphWeights,
	state graphRank,
) ([]float64, error) {
	teleport, rank, next := state.teleport, state.current, state.next
	for iteration := 0; iteration < iterationCount; iteration++ {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("compute domain authority: %w", err)
		}
		dangling := 0.0
		for index, weight := range weights.outgoing {
			if weight == 0 {
				dangling += rank[index]
			}
		}
		for index := range next {
			next[index] = (1-dampingFactor)*teleport[index] + dampingFactor*dangling*teleport[index]
		}
		for index, edge := range edges {
			if index%16384 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, fmt.Errorf("compute domain authority: %w", err)
				}
			}
			next[edge.Target] += dampingFactor * rank[edge.Source] * weights.edges[index] / weights.outgoing[edge.Source]
		}
		rank, next = next, rank
	}
	return rank, nil
}

func graphTeleport(domains []string, options DomainOptions) []float64 {
	trusted := make(map[string]struct{}, len(options.TrustedDomains))
	for _, value := range options.TrustedDomains {
		if domain := domainFromValue(value); domain != "" {
			trusted[domain] = struct{}{}
		}
	}
	trustedInGraph := 0
	for _, domain := range domains {
		if _, found := trusted[domain]; found {
			trustedInGraph++
		}
	}
	blend := options.TrustBlend
	if trustedInGraph == 0 {
		blend = 0
	}
	uniform := (1 - blend) / float64(len(domains))
	trustedShare := 0.0
	if trustedInGraph > 0 {
		trustedShare = blend / float64(trustedInGraph)
	}
	teleport := make([]float64, len(domains))
	for index, domain := range domains {
		teleport[index] = uniform
		if _, found := trusted[domain]; found {
			teleport[index] += trustedShare
		}
	}
	return teleport
}

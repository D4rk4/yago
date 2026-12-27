package corpussignals

import (
	"container/heap"
	"context"
	"encoding/binary"
	"fmt"
	"sort"

	"github.com/D4rk4/yago/yagonode/internal/hostrank"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type graphRunCursor struct {
	ordinal int
	chunk   int
	data    []byte
}

type graphRunQueue []*graphRunCursor

func (q graphRunQueue) Len() int { return len(q) }
func (q graphRunQueue) Less(left, right int) bool {
	return edgeBefore(readDomainEdge(q[left].data), readDomainEdge(q[right].data))
}
func (q graphRunQueue) Swap(left, right int) { q[left], q[right] = q[right], q[left] }
func (q *graphRunQueue) Push(value any)      { *q = append(*q, value.(*graphRunCursor)) }
func (q *graphRunQueue) Pop() any {
	last := len(*q) - 1
	value := (*q)[last]
	*q = (*q)[:last]
	return value
}

func graphRunKey(run, chunk int) vault.Key {
	key := binary.BigEndian.AppendUint32(nil, uint32(run))
	return binary.BigEndian.AppendUint32(key, uint32(chunk))
}

func (b *DomainGraphBuilder) readRunChunk(ctx context.Context, cursor *graphRunCursor) error {
	var found bool
	if err := b.repository.storage.View(ctx, func(tx *vault.Txn) error {
		var err error
		cursor.data, found, err = b.repository.runs.Get(
			tx,
			graphRunKey(cursor.ordinal, cursor.chunk),
		)
		if err != nil {
			return fmt.Errorf("read domain graph run chunk: %w", err)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("read domain graph run: %w", err)
	}
	if !found {
		return fmt.Errorf("domain graph run chunk is missing")
	}
	if len(cursor.data) == 0 || len(cursor.data)%10 != 0 ||
		len(cursor.data) > graphRunChunkEntries*10 {
		return fmt.Errorf("invalid domain graph run")
	}
	return nil
}

func (b *DomainGraphBuilder) mergeStoredGraphRuns(
	ctx context.Context,
) (hostrank.DomainGraph, error) {
	queue, err := b.openGraphRuns(ctx)
	if err != nil {
		return hostrank.DomainGraph{}, err
	}
	edges := make([]hostrank.DomainEdge, 0)
	var previous hostrank.DomainEdge
	dropped := false
	processed := 0
	for len(queue) > 0 {
		if processed%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return hostrank.DomainGraph{}, fmt.Errorf("merge domain graph runs: %w", err)
			}
		}
		processed++
		next, err := b.popRunEdge(ctx, &queue)
		if err != nil {
			return hostrank.DomainGraph{}, err
		}
		edges, previous, dropped = b.mergeGraphEdge(edges, previous, dropped, next)
	}
	graph := hostrank.DomainGraph{Domains: b.domains, Edges: edges}
	if b.drops.Edges > 0 {
		graph = compactGraphDomains(graph)
	}
	return graph, nil
}

func (b *DomainGraphBuilder) mergeGraphEdge(
	edges []hostrank.DomainEdge,
	previous hostrank.DomainEdge,
	dropped bool,
	next hostrank.DomainEdge,
) ([]hostrank.DomainEdge, hostrank.DomainEdge, bool) {
	if dropped {
		if !sameEdge(previous, next) {
			b.drops.Edges++
			previous = next
		}
		return edges, previous, true
	}
	if len(edges) > 0 && sameEdge(edges[len(edges)-1], next) {
		edges[len(edges)-1] = mergeDomainEdge(edges[len(edges)-1], next)
		return edges, previous, false
	}
	if len(edges) == b.limits.edges {
		b.drops.Edges++
		return edges, next, true
	}
	return append(edges, next), previous, false
}

func (b *DomainGraphBuilder) openGraphRuns(ctx context.Context) (graphRunQueue, error) {
	queue := make(graphRunQueue, 0, len(b.runs))
	for ordinal := range b.runs {
		cursor := &graphRunCursor{ordinal: ordinal}
		if err := b.readRunChunk(ctx, cursor); err != nil {
			return nil, err
		}
		queue = append(queue, cursor)
	}
	heap.Init(&queue)
	return queue, nil
}

func (b *DomainGraphBuilder) popRunEdge(
	ctx context.Context,
	queue *graphRunQueue,
) (hostrank.DomainEdge, error) {
	cursor := heap.Pop(queue).(*graphRunCursor)
	next := readDomainEdge(cursor.data)
	cursor.data = cursor.data[10:]
	if len(cursor.data) == 0 && cursor.chunk+1 < b.runs[cursor.ordinal] {
		cursor.chunk++
		if err := b.readRunChunk(ctx, cursor); err != nil {
			return hostrank.DomainEdge{}, err
		}
	}
	if len(cursor.data) > 0 {
		heap.Push(queue, cursor)
	}
	return next, nil
}

func sortGraphDomains(graph hostrank.DomainGraph) hostrank.DomainGraph {
	identities := make([]uint32, len(graph.Domains))
	for index := range identities {
		identities[index] = uint32(index)
	}
	sort.Slice(identities, func(left, right int) bool {
		return graph.Domains[identities[left]] < graph.Domains[identities[right]]
	})
	domains := make([]string, len(graph.Domains))
	reassigned := make([]uint32, len(graph.Domains))
	for index, old := range identities {
		domains[index] = graph.Domains[old]
		reassigned[old] = uint32(index)
	}
	for index := range graph.Edges {
		graph.Edges[index].Source = reassigned[graph.Edges[index].Source]
		graph.Edges[index].Target = reassigned[graph.Edges[index].Target]
	}
	sort.Slice(graph.Edges, func(left, right int) bool {
		return edgeBefore(graph.Edges[left], graph.Edges[right])
	})
	graph.Domains = domains
	return graph
}

func compactGraphDomains(graph hostrank.DomainGraph) hostrank.DomainGraph {
	used := make([]bool, len(graph.Domains))
	for _, edge := range graph.Edges {
		used[edge.Source] = true
		used[edge.Target] = true
	}
	identities := make([]uint32, len(graph.Domains))
	domains := make([]string, 0, len(graph.Domains))
	for index, domain := range graph.Domains {
		if used[index] {
			identities[index] = uint32(len(domains))
			domains = append(domains, domain)
		}
	}
	for index := range graph.Edges {
		graph.Edges[index].Source = identities[graph.Edges[index].Source]
		graph.Edges[index].Target = identities[graph.Edges[index].Target]
	}
	graph.Domains = domains
	return graph
}

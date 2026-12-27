package corpussignals

import (
	"container/heap"
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"sort"

	"github.com/D4rk4/yago/yagonode/internal/hostrank"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const (
	maximumGraphDomains  = 2_000_000
	maximumGraphEdges    = 8_000_000
	maximumGraphVotes    = 32_000_000
	maximumPageTargets   = 16_384
	graphRunEntries      = 16_384
	graphRunBucket       = vault.Name("corpus_domain_graph_runs")
	graphEdgeBucket      = vault.Name("corpus_domain_graph_edges")
	graphDomainBucket    = vault.Name("corpus_domain_graph_domains")
	graphAuthorityBucket = vault.Name("corpus_domain_graph_authority")
)

type graphBytesCodec struct{}

func (graphBytesCodec) Encode(value []byte) ([]byte, error) { return value, nil }
func (graphBytesCodec) Decode(value []byte) ([]byte, error) {
	return append([]byte(nil), value...), nil
}

type DomainGraphBuilder struct {
	repository *CheckpointRepository
	domains    []string
	identities map[string]uint32
	pending    []hostrank.DomainEdge
	runs       int
	votes      int
}

func (r *CheckpointRepository) BeginDomainGraph(ctx context.Context) (*DomainGraphBuilder, error) {
	if err := r.clearGraphBucket(ctx, graphRunBucket, r.runs); err != nil {
		return nil, err
	}

	return &DomainGraphBuilder{
		repository: r,
		domains:    []string{},
		identities: make(map[string]uint32),
		pending:    make([]hostrank.DomainEdge, 0, graphRunEntries),
	}, nil
}

func (b *DomainGraphBuilder) AddPage(ctx context.Context, sourceURL string, citations []hostrank.Citation) error {
	source := hostrank.RegistrableDomain(sourceURL)
	if source == "" || len(source) > maximumCheckpointDomainBytes || len(sourceURL) > maximumCheckpointURLBytes {
		return nil
	}
	targets := make(map[string]float64, min(len(citations), maximumPageTargets))
	for _, citation := range citations {
		if len(citation.TargetURL) > maximumCheckpointURLBytes || citation.Confidence <= 0 ||
			math.IsNaN(citation.Confidence) || math.IsInf(citation.Confidence, 0) {
			continue
		}
		target := hostrank.RegistrableDomain(citation.TargetURL)
		if target == "" || target == source || len(target) > maximumCheckpointDomainBytes {
			continue
		}
		if _, exists := targets[target]; !exists && len(targets) == maximumPageTargets {
			return fmt.Errorf("domain graph page exceeds %d targets", maximumPageTargets)
		}
		targets[target] = max(targets[target], citation.Confidence)
	}
	ordered := make([]string, 0, len(targets))
	for target := range targets {
		ordered = append(ordered, target)
	}
	sort.Strings(ordered)
	for _, target := range ordered {
		if b.votes == maximumGraphVotes {
			return fmt.Errorf("domain graph exceeds %d page votes", maximumGraphVotes)
		}
		b.votes++
		sourceID, err := b.domain(source)
		if err != nil {
			return err
		}
		targetID, err := b.domain(target)
		if err != nil {
			return err
		}
		edge := hostrank.DomainEdge{Source: sourceID, Target: targetID}
		if targets[target] >= 1 {
			edge.FullPages = 1
		} else {
			edge.WeakPages = 1
		}
		b.pending = append(b.pending, edge)
		if len(b.pending) == graphRunEntries {
			if err := b.flush(ctx); err != nil {
				return err
			}
		}
	}

	return ctx.Err()
}

func (b *DomainGraphBuilder) domain(domain string) (uint32, error) {
	if identity, found := b.identities[domain]; found {
		return identity, nil
	}
	if len(b.domains) >= maximumGraphDomains {
		return 0, fmt.Errorf("domain graph exceeds %d domains", maximumGraphDomains)
	}
	identity := uint32(len(b.domains))
	b.domains = append(b.domains, domain)
	b.identities[domain] = identity

	return identity, nil
}

func (b *DomainGraphBuilder) flush(ctx context.Context) error {
	if len(b.pending) == 0 {
		return ctx.Err()
	}
	sort.Slice(b.pending, func(left, right int) bool { return edgeBefore(b.pending[left], b.pending[right]) })
	values := make([]byte, 0, len(b.pending)*10)
	for index := 0; index < len(b.pending); {
		edge := b.pending[index]
		index++
		for index < len(b.pending) && sameEdge(edge, b.pending[index]) {
			edge = mergeDomainEdge(edge, b.pending[index])
			index++
		}
		values = appendDomainEdge(values, edge)
	}
	key := graphOrdinal(uint32(b.runs))
	if err := b.repository.storage.Update(ctx, func(tx *vault.Txn) error {
		return b.repository.runs.Put(tx, key, values)
	}); err != nil {
		return fmt.Errorf("write domain graph run: %w", err)
	}
	b.runs++
	b.pending = b.pending[:0]

	return nil
}

func (b *DomainGraphBuilder) Finish(ctx context.Context) (hostrank.DomainGraph, error) {
	if err := b.flush(ctx); err != nil {
		return hostrank.DomainGraph{}, err
	}
	runs := make([][]byte, b.runs)
	for index := range runs {
		err := b.repository.storage.View(ctx, func(tx *vault.Txn) error {
			value, found, err := b.repository.runs.Get(tx, graphOrdinal(uint32(index)))
			if err != nil {
				return err
			}
			if !found {
				return fmt.Errorf("domain graph run is missing")
			}
			runs[index] = value
			return nil
		})
		if err != nil {
			return hostrank.DomainGraph{}, err
		}
	}
	return mergeGraphRuns(ctx, b.domains, runs)
}

func mergeGraphRuns(ctx context.Context, domains []string, runs [][]byte) (hostrank.DomainGraph, error) {
	queue := make(graphRunQueue, 0, len(runs))
	for _, run := range runs {
		if len(run)%10 != 0 {
			return hostrank.DomainGraph{}, fmt.Errorf("invalid domain graph run")
		}
		if len(run) > 0 {
			queue = append(queue, run)
		}
	}
	heap.Init(&queue)
	edges := make([]hostrank.DomainEdge, 0)
	processed := 0
	for len(queue) > 0 {
		if processed%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return hostrank.DomainGraph{}, err
			}
		}
		processed++
		run := heap.Pop(&queue).([]byte)
		next := readDomainEdge(run)
		if len(run) > 10 {
			heap.Push(&queue, run[10:])
		}
		if len(edges) > 0 && sameEdge(edges[len(edges)-1], next) {
			edges[len(edges)-1] = mergeDomainEdge(edges[len(edges)-1], next)
			continue
		}
		if len(edges) == maximumGraphEdges {
			return hostrank.DomainGraph{}, fmt.Errorf("domain graph exceeds %d edges", maximumGraphEdges)
		}
		edges = append(edges, next)
	}

	return hostrank.DomainGraph{Domains: domains, Edges: edges}, nil
}

type graphRunQueue [][]byte

func (q graphRunQueue) Len() int { return len(q) }
func (q graphRunQueue) Less(left, right int) bool {
	return edgeBefore(readDomainEdge(q[left]), readDomainEdge(q[right]))
}
func (q graphRunQueue) Swap(left, right int) { q[left], q[right] = q[right], q[left] }
func (q *graphRunQueue) Push(value any)      { *q = append(*q, value.([]byte)) }
func (q *graphRunQueue) Pop() any {
	last := len(*q) - 1
	value := (*q)[last]
	*q = (*q)[:last]
	return value
}

func edgeBefore(left, right hostrank.DomainEdge) bool {
	return left.Source < right.Source || left.Source == right.Source && left.Target < right.Target
}

func sameEdge(left, right hostrank.DomainEdge) bool {
	return left.Source == right.Source && left.Target == right.Target
}

func mergeDomainEdge(left, right hostrank.DomainEdge) hostrank.DomainEdge {
	left.FullPages = min(hostrank.MaximumSourcePagesPerDomain, left.FullPages+right.FullPages)
	left.WeakPages = min(hostrank.MaximumSourcePagesPerDomain-left.FullPages, left.WeakPages+right.WeakPages)
	return left
}

func appendDomainEdge(value []byte, edge hostrank.DomainEdge) []byte {
	value = binary.BigEndian.AppendUint32(value, edge.Source)
	value = binary.BigEndian.AppendUint32(value, edge.Target)
	return append(value, edge.FullPages, edge.WeakPages)
}

func readDomainEdge(value []byte) hostrank.DomainEdge {
	return hostrank.DomainEdge{Source: binary.BigEndian.Uint32(value), Target: binary.BigEndian.Uint32(value[4:]), FullPages: value[8], WeakPages: value[9]}
}

func graphOrdinal(ordinal uint32) vault.Key {
	return binary.BigEndian.AppendUint32(nil, ordinal)
}

func (r *CheckpointRepository) clearGraphBucket(ctx context.Context, name vault.Name, records *vault.Keyspace[[]byte]) error {
	for {
		var page vault.BucketPage
		if err := r.storage.View(ctx, func(tx *vault.Txn) error {
			var err error
			page, err = tx.ReadBucketPage(name, nil, 256)
			return err
		}); err != nil {
			return err
		}
		if len(page.Entries) == 0 {
			return nil
		}
		if err := r.storage.Update(ctx, func(tx *vault.Txn) error {
			for _, entry := range page.Entries {
				if _, err := records.Delete(tx, entry.Key); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
}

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
	graphRunChunkEntries = 256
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

type graphLimits struct {
	domains     int
	edges       int
	votes       int
	pageTargets int
}

type DomainGraphDrops struct {
	Domains     int
	Edges       int
	Votes       int
	PageTargets int
}

type DomainGraphBuilder struct {
	repository *CheckpointRepository
	domains    []string
	identities map[string]uint32
	pending    []hostrank.DomainEdge
	runs       []int
	votes      int
	limits     graphLimits
	drops      DomainGraphDrops
}

func (b *DomainGraphBuilder) Drops() DomainGraphDrops { return b.drops }

func (r *CheckpointRepository) BeginDomainGraph(ctx context.Context) (*DomainGraphBuilder, error) {
	if err := r.clearGraphBucket(ctx, graphRunBucket, r.runs); err != nil {
		return nil, err
	}

	return &DomainGraphBuilder{
		repository: r,
		domains:    []string{},
		identities: make(map[string]uint32),
		pending:    make([]hostrank.DomainEdge, 0, graphRunEntries),
		limits: graphLimits{
			domains: maximumGraphDomains, edges: maximumGraphEdges,
			votes: maximumGraphVotes, pageTargets: maximumPageTargets,
		},
	}, nil
}

func (b *DomainGraphBuilder) AddPage(
	ctx context.Context,
	sourceURL string,
	citations []hostrank.Citation,
) error {
	source := hostrank.RegistrableDomain(sourceURL)
	if source == "" || len(source) > maximumCheckpointDomainBytes ||
		len(sourceURL) > maximumCheckpointURLBytes {
		return nil
	}
	targets, ordered := b.pageTargets(source, citations)
	for _, target := range ordered {
		if err := b.addVote(ctx, source, target, targets[target]); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("add domain graph page: %w", err)
	}
	return nil
}

func (b *DomainGraphBuilder) pageTargets(
	source string,
	citations []hostrank.Citation,
) (map[string]float64, graphTargetQueue) {
	targets := make(map[string]float64, min(len(citations), b.limits.pageTargets))
	ordered := make(graphTargetQueue, 0, min(len(citations), b.limits.pageTargets))
	for _, citation := range citations {
		target := graphPageTarget(source, citation)
		if target == "" {
			continue
		}
		if existing, exists := targets[target]; exists {
			targets[target] = max(existing, citation.Confidence)
			continue
		}
		if len(targets) == b.limits.pageTargets {
			b.drops.PageTargets++
			if target >= ordered[0] {
				continue
			}
			delete(targets, heap.Pop(&ordered).(string))
		}
		targets[target] = citation.Confidence
		heap.Push(&ordered, target)
	}
	sort.Strings(ordered)
	return targets, ordered
}

func graphPageTarget(source string, citation hostrank.Citation) string {
	if len(citation.TargetURL) > maximumCheckpointURLBytes || citation.Confidence <= 0 ||
		math.IsNaN(citation.Confidence) || math.IsInf(citation.Confidence, 0) {
		return ""
	}
	target := hostrank.RegistrableDomain(citation.TargetURL)
	if target == source || len(target) > maximumCheckpointDomainBytes {
		return ""
	}
	return target
}

func (b *DomainGraphBuilder) addVote(
	ctx context.Context,
	source, target string,
	confidence float64,
) error {
	if b.votes >= b.limits.votes {
		b.drops.Votes++
		return nil
	}
	missing := 0
	if _, found := b.identities[source]; !found {
		missing++
	}
	if _, found := b.identities[target]; !found {
		missing++
	}
	if len(b.domains)+missing > b.limits.domains {
		b.drops.Domains++
		return nil
	}
	b.votes++
	edge := hostrank.DomainEdge{Source: b.domain(source), Target: b.domain(target)}
	if confidence >= 1 {
		edge.FullPages = 1
	} else {
		edge.WeakPages = 1
	}
	b.pending = append(b.pending, edge)
	if len(b.pending) == graphRunEntries {
		return b.flush(ctx)
	}
	return nil
}

func (b *DomainGraphBuilder) domain(domain string) uint32 {
	if identity, found := b.identities[domain]; found {
		return identity
	}
	identity := uint32(len(b.domains))
	b.domains = append(b.domains, domain)
	b.identities[domain] = identity

	return identity
}

type graphTargetQueue []string

func (q graphTargetQueue) Len() int           { return len(q) }
func (q graphTargetQueue) Less(i, j int) bool { return q[i] > q[j] }
func (q graphTargetQueue) Swap(i, j int)      { q[i], q[j] = q[j], q[i] }
func (q *graphTargetQueue) Push(value any)    { *q = append(*q, value.(string)) }
func (q *graphTargetQueue) Pop() any {
	last := len(*q) - 1
	value := (*q)[last]
	*q = (*q)[:last]
	return value
}

func (b *DomainGraphBuilder) flush(ctx context.Context) error {
	if len(b.pending) == 0 {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("flush domain graph run: %w", err)
		}
		return nil
	}
	sort.Slice(
		b.pending,
		func(left, right int) bool { return edgeBefore(b.pending[left], b.pending[right]) },
	)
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
	if err := b.repository.storage.Update(ctx, func(tx *vault.Txn) error {
		for start := 0; start < len(values); start += graphRunChunkEntries * 10 {
			end := min(start+graphRunChunkEntries*10, len(values))
			if err := b.repository.runs.Put(
				tx,
				graphRunKey(len(b.runs), start/(graphRunChunkEntries*10)),
				values[start:end],
			); err != nil {
				return fmt.Errorf("write domain graph run chunk: %w", err)
			}
		}
		return nil
	}); err != nil {
		return fmt.Errorf("write domain graph run: %w", err)
	}
	b.runs = append(b.runs, (len(values)+graphRunChunkEntries*10-1)/(graphRunChunkEntries*10))
	b.pending = b.pending[:0]

	return nil
}

func (b *DomainGraphBuilder) Finish(ctx context.Context) (hostrank.DomainGraph, error) {
	if err := b.flush(ctx); err != nil {
		return hostrank.DomainGraph{}, err
	}
	graph, err := b.mergeStoredGraphRuns(ctx)
	if err != nil {
		return hostrank.DomainGraph{}, err
	}
	if err := b.repository.clearGraphBucket(ctx, graphRunBucket, b.repository.runs); err != nil {
		return hostrank.DomainGraph{}, fmt.Errorf("delete domain graph runs: %w", err)
	}
	return sortGraphDomains(graph), nil
}

func edgeBefore(left, right hostrank.DomainEdge) bool {
	return left.Source < right.Source || left.Source == right.Source && left.Target < right.Target
}

func sameEdge(left, right hostrank.DomainEdge) bool {
	return left.Source == right.Source && left.Target == right.Target
}

func mergeDomainEdge(left, right hostrank.DomainEdge) hostrank.DomainEdge {
	left.FullPages = min(hostrank.MaximumSourcePagesPerDomain, left.FullPages+right.FullPages)
	left.WeakPages = min(
		hostrank.MaximumSourcePagesPerDomain-left.FullPages,
		left.WeakPages+right.WeakPages,
	)
	return left
}

func appendDomainEdge(value []byte, edge hostrank.DomainEdge) []byte {
	value = binary.BigEndian.AppendUint32(value, edge.Source)
	value = binary.BigEndian.AppendUint32(value, edge.Target)
	return append(value, edge.FullPages, edge.WeakPages)
}

func readDomainEdge(value []byte) hostrank.DomainEdge {
	return hostrank.DomainEdge{
		Source:    binary.BigEndian.Uint32(value),
		Target:    binary.BigEndian.Uint32(value[4:]),
		FullPages: value[8],
		WeakPages: value[9],
	}
}

func (r *CheckpointRepository) clearGraphBucket(
	ctx context.Context,
	name vault.Name,
	records *vault.Keyspace[[]byte],
) error {
	for {
		var page vault.BucketKeyPage
		if err := r.storage.View(ctx, func(tx *vault.Txn) error {
			var err error
			page, err = tx.ReadBucketKeyPage(name, nil, 256)
			if err != nil {
				return fmt.Errorf("read domain graph keys: %w", err)
			}
			return nil
		}); err != nil {
			return fmt.Errorf("read domain graph bucket: %w", err)
		}
		if len(page.Keys) == 0 {
			return nil
		}
		if err := r.storage.Update(ctx, func(tx *vault.Txn) error {
			for _, key := range page.Keys {
				if _, err := records.Delete(tx, key); err != nil {
					return fmt.Errorf("delete domain graph key: %w", err)
				}
			}
			return nil
		}); err != nil {
			return fmt.Errorf("delete domain graph keys: %w", err)
		}
	}
}

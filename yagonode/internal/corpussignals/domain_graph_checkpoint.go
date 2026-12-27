package corpussignals

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"

	"github.com/D4rk4/yago/yagonode/internal/hostrank"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const graphChunkEntries = 4096

func validGraphCheckpointHeader(record checkpointRecord) bool {
	checkpoint := record.Checkpoint
	if record.Format == checkpointFormat {
		return checkpoint.GraphSlot == 0 && checkpoint.GraphDomains == 0 &&
			checkpoint.GraphEdges == 0 && checkpoint.AuthoritySlot == 0
	}
	return validGraphSlots(checkpoint) && validGraphCounts(checkpoint)
}

func validGraphSlots(checkpoint Checkpoint) bool {
	return checkpoint.GraphSlot >= 1 && checkpoint.GraphSlot <= 2 &&
		checkpoint.AuthoritySlot >= 1 && checkpoint.AuthoritySlot <= 2
}

func validGraphCounts(checkpoint Checkpoint) bool {
	return checkpoint.GraphDomains >= 0 && checkpoint.GraphDomains <= maximumGraphDomains &&
		checkpoint.GraphEdges >= 0 && checkpoint.GraphEdges <= maximumGraphEdges
}

func (r *CheckpointRepository) registerGraphRecords() error {
	var err error
	if r.runs, err = vault.RegisterKeyspace(
		r.storage,
		graphRunBucket,
		graphBytesCodec{},
	); err != nil {
		return fmt.Errorf("register domain graph runs: %w", err)
	}
	if r.edges, err = vault.RegisterKeyspace(
		r.storage,
		graphEdgeBucket,
		graphBytesCodec{},
	); err != nil {
		return fmt.Errorf("register domain graph edges: %w", err)
	}
	if r.domains, err = vault.RegisterKeyspace(
		r.storage,
		graphDomainBucket,
		graphBytesCodec{},
	); err != nil {
		return fmt.Errorf("register domain graph domains: %w", err)
	}
	if r.authority, err = vault.RegisterKeyspace(
		r.storage,
		graphAuthorityBucket,
		graphBytesCodec{},
	); err != nil {
		return fmt.Errorf("register domain graph authority: %w", err)
	}
	return nil
}

func graphSlotKey(slot int, ordinal int) vault.Key {
	key := []byte{byte(slot)}
	return binary.BigEndian.AppendUint32(key, uint32(ordinal))
}

func (r *CheckpointRepository) writeDomainGraph(ctx context.Context, checkpoint *Checkpoint) error {
	if err := validateDomainGraph(checkpoint.Graph, checkpoint.Authority); err != nil {
		return err
	}
	current, err := r.currentGraphCheckpoint(ctx)
	if err != nil {
		return err
	}
	slot := 1
	if current.Checkpoint.GraphSlot == 1 {
		slot = 2
	}
	authoritySlot := 3 - current.Checkpoint.AuthoritySlot
	if current.Checkpoint.AuthoritySlot == 0 {
		authoritySlot = slot
	}
	if current.Checkpoint.Generation == ^uint64(0) {
		return fmt.Errorf("domain graph generation is exhausted")
	}
	if err := r.writeDomainGraphNames(ctx, checkpoint, slot, authoritySlot); err != nil {
		return err
	}
	if err := r.writeDomainGraphEdges(ctx, checkpoint.Graph.Edges, slot); err != nil {
		return err
	}
	checkpoint.GraphSlot = slot
	checkpoint.AuthoritySlot = authoritySlot
	checkpoint.Generation = current.Checkpoint.Generation + 1
	checkpoint.GraphDomains = len(checkpoint.Graph.Domains)
	checkpoint.GraphEdges = len(checkpoint.Graph.Edges)
	checkpoint.Authority = hostrank.EmptyAuthorityTable()
	checkpoint.Citations = []hostrank.Citation{}
	return nil
}

func (r *CheckpointRepository) currentGraphCheckpoint(
	ctx context.Context,
) (checkpointRecord, error) {
	var current checkpointRecord
	if err := r.storage.View(ctx, func(tx *vault.Txn) error {
		var err error
		current, _, err = r.records.Get(tx, checkpointKey)
		if errors.Is(err, vault.ErrCorruptValue) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read current graph checkpoint: %w", err)
		}
		return nil
	}); err != nil {
		return checkpointRecord{}, fmt.Errorf("load current graph checkpoint: %w", err)
	}
	return current, nil
}

func (r *CheckpointRepository) writeDomainGraphNames(
	ctx context.Context,
	checkpoint *Checkpoint,
	slot, authoritySlot int,
) error {
	ordinal := 0
	var names, authority []byte
	var writeErr error
	checkpoint.Authority.Each(func(domain string, evidence hostrank.AuthorityEvidence) {
		if writeErr != nil {
			return
		}
		names = binary.BigEndian.AppendUint16(names, uint16(len(domain)))
		names = append(names, domain...)
		authority = binary.BigEndian.AppendUint64(authority, math.Float64bits(evidence.Score))
		authority = binary.BigEndian.AppendUint64(authority, math.Float64bits(evidence.Confidence))
		if len(authority) == graphChunkEntries*16 {
			writeErr = r.writeGraphNameChunk(
				ctx,
				graphSlotKey(slot, ordinal),
				graphSlotKey(authoritySlot, ordinal),
				names,
				authority,
			)
			ordinal++
			names, authority = nil, nil
		}
	})
	if writeErr != nil {
		return writeErr
	}
	if len(authority) > 0 {
		return r.writeGraphNameChunk(
			ctx,
			graphSlotKey(slot, ordinal),
			graphSlotKey(authoritySlot, ordinal),
			names,
			authority,
		)
	}
	return nil
}

func (r *CheckpointRepository) writeGraphNameChunk(
	ctx context.Context, nameKey, authorityKey vault.Key, names, authority []byte,
) error {
	if err := r.storage.Update(ctx, func(tx *vault.Txn) error {
		if err := r.domains.Put(tx, nameKey, names); err != nil {
			return fmt.Errorf("write domain graph names: %w", err)
		}
		if err := r.authority.Put(tx, authorityKey, authority); err != nil {
			return fmt.Errorf("write domain graph authority: %w", err)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("write domain graph names and authority: %w", err)
	}
	return nil
}

func (r *CheckpointRepository) writeDomainGraphEdges(
	ctx context.Context,
	edges []hostrank.DomainEdge,
	slot int,
) error {
	for start := 0; start < len(edges); start += graphChunkEntries {
		end := min(start+graphChunkEntries, len(edges))
		var data []byte
		for _, edge := range edges[start:end] {
			data = appendDomainEdge(data, edge)
		}
		if err := r.storage.Update(ctx, func(tx *vault.Txn) error {
			if err := r.edges.Put(
				tx,
				graphSlotKey(slot, start/graphChunkEntries),
				data,
			); err != nil {
				return fmt.Errorf("write domain graph edge chunk: %w", err)
			}
			return nil
		}); err != nil {
			return fmt.Errorf("write domain graph edges: %w", err)
		}
	}
	return nil
}

func (r *CheckpointRepository) loadCheckpointGraph(
	ctx context.Context,
	checkpoint *Checkpoint,
) error {
	if checkpoint.GraphSlot == 0 {
		return nil
	}
	return r.loadDomainGraph(ctx, checkpoint)
}

func (r *CheckpointRepository) loadDomainGraph(ctx context.Context, checkpoint *Checkpoint) error {
	if !validGraphSlots(*checkpoint) || !validGraphCounts(*checkpoint) {
		return fmt.Errorf("invalid domain graph checkpoint")
	}
	graph := hostrank.DomainGraph{
		Domains: make([]string, 0, checkpoint.GraphDomains),
		Edges:   make([]hostrank.DomainEdge, 0, checkpoint.GraphEdges),
	}
	evidence := make([]hostrank.AuthorityEvidence, 0, checkpoint.GraphDomains)
	if err := r.loadDomainGraphNames(
		ctx,
		checkpoint,
		&graph,
		&evidence,
		checkpoint.AuthoritySlot,
	); err != nil {
		return err
	}
	if err := r.loadDomainGraphEdges(ctx, checkpoint, &graph); err != nil {
		return err
	}
	authority, err := hostrank.NewSortedAuthorityTable(graph.Domains, evidence)
	if err != nil {
		return fmt.Errorf("load graph authority: %w", err)
	}
	if err := validateDomainGraph(graph, authority); err != nil {
		return err
	}
	checkpoint.Graph = graph
	checkpoint.Authority = authority
	return nil
}

func (r *CheckpointRepository) loadDomainGraphNames(
	ctx context.Context,
	checkpoint *Checkpoint,
	graph *hostrank.DomainGraph,
	evidence *[]hostrank.AuthorityEvidence,
	authoritySlot int,
) error {
	for start := 0; start < checkpoint.GraphDomains; start += graphChunkEntries {
		key := graphSlotKey(checkpoint.GraphSlot, start/graphChunkEntries)
		authorityKey := graphSlotKey(authoritySlot, start/graphChunkEntries)
		var names, values []byte
		if err := r.storage.View(ctx, func(tx *vault.Txn) error {
			var found bool
			var err error
			if names, found, err = r.domains.Get(tx, key); err != nil {
				return fmt.Errorf("read graph domains: %w", err)
			} else if !found {
				return fmt.Errorf("graph domains are missing")
			}
			if values, found, err = r.authority.Get(tx, authorityKey); err != nil {
				return fmt.Errorf("read graph authority: %w", err)
			} else if !found {
				return fmt.Errorf("graph authority is missing")
			}
			return nil
		}); err != nil {
			return fmt.Errorf("load graph domain chunk: %w", err)
		}
		if err := decodeGraphDomainChunk(
			graph,
			evidence,
			names,
			values,
			min(graphChunkEntries, checkpoint.GraphDomains-start),
		); err != nil {
			return err
		}
	}
	return nil
}

func decodeGraphDomainChunk(
	graph *hostrank.DomainGraph,
	evidence *[]hostrank.AuthorityEvidence,
	names, values []byte,
	count int,
) error {
	for range count {
		if len(values) < 16 {
			return fmt.Errorf("invalid graph domain chunk")
		}
		domain, remaining, err := readGraphDomainName(names)
		if err != nil {
			return err
		}
		names = remaining
		graph.Domains = append(graph.Domains, domain)
		*evidence = append(*evidence, hostrank.AuthorityEvidence{
			Score:      math.Float64frombits(binary.BigEndian.Uint64(values)),
			Confidence: math.Float64frombits(binary.BigEndian.Uint64(values[8:])),
		})
		values = values[16:]
	}
	if len(names) != 0 || len(values) != 0 {
		return fmt.Errorf("invalid graph domain chunk size")
	}
	return nil
}

func readGraphDomainName(names []byte) (string, []byte, error) {
	if len(names) < 2 {
		return "", nil, fmt.Errorf("invalid graph domain chunk")
	}
	length := int(binary.BigEndian.Uint16(names))
	names = names[2:]
	if length == 0 || length > maximumCheckpointDomainBytes || length > len(names) {
		return "", nil, fmt.Errorf("invalid graph domain length")
	}
	return string(names[:length]), names[length:], nil
}

func (r *CheckpointRepository) loadDomainGraphEdges(
	ctx context.Context,
	checkpoint *Checkpoint,
	graph *hostrank.DomainGraph,
) error {
	for start := 0; start < checkpoint.GraphEdges; start += graphChunkEntries {
		var data []byte
		if err := r.storage.View(ctx, func(tx *vault.Txn) error {
			var found bool
			var err error
			data, found, err = r.edges.Get(
				tx,
				graphSlotKey(checkpoint.GraphSlot, start/graphChunkEntries),
			)
			if err != nil {
				return fmt.Errorf("read graph edges: %w", err)
			}
			if !found {
				return fmt.Errorf("graph edges are missing")
			}
			return nil
		}); err != nil {
			return fmt.Errorf("load graph edge chunk: %w", err)
		}
		if len(data) != min(graphChunkEntries, checkpoint.GraphEdges-start)*10 {
			return fmt.Errorf("invalid graph edge chunk size")
		}
		for len(data) > 0 {
			graph.Edges = append(graph.Edges, readDomainEdge(data))
			data = data[10:]
		}
	}
	return nil
}

func validateDomainGraph(graph hostrank.DomainGraph, authority hostrank.AuthorityTable) error {
	if len(graph.Domains) > maximumGraphDomains || len(graph.Edges) > maximumGraphEdges {
		return fmt.Errorf("domain graph exceeds collection limits")
	}
	if authority.Len() != len(graph.Domains) {
		return fmt.Errorf("domain graph authority does not match domains")
	}
	index := 0
	matched := true
	authority.Each(func(domain string, _ hostrank.AuthorityEvidence) {
		if graph.Domains[index] != domain {
			matched = false
		}
		index++
	})
	if !matched {
		return fmt.Errorf("domain graph authority does not match domains")
	}
	if err := validateAuthority(authority); err != nil {
		return err
	}
	return validateGraphEdges(graph)
}

func validateGraphEdges(graph hostrank.DomainGraph) error {
	for index, edge := range graph.Edges {
		if !validGraphEdge(edge, len(graph.Domains)) ||
			index > 0 && !edgeBefore(graph.Edges[index-1], edge) {
			return fmt.Errorf("invalid domain graph edge")
		}
	}
	return nil
}

func validGraphEdge(edge hostrank.DomainEdge, domains int) bool {
	return int(edge.Source) < domains && int(edge.Target) < domains && edge.Source != edge.Target &&
		(edge.FullPages != 0 || edge.WeakPages != 0) &&
		int(edge.FullPages)+int(edge.WeakPages) <= hostrank.MaximumSourcePagesPerDomain
}

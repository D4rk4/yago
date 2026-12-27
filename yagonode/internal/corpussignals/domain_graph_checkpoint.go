package corpussignals

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"

	"github.com/D4rk4/yago/yagonode/internal/hostrank"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const graphChunkEntries = 4096

func (r *CheckpointRepository) registerGraphRecords() error {
	var err error
	if r.runs, err = vault.RegisterKeyspace(r.storage, graphRunBucket, graphBytesCodec{}); err != nil {
		return err
	}
	if r.edges, err = vault.RegisterKeyspace(r.storage, graphEdgeBucket, graphBytesCodec{}); err != nil {
		return err
	}
	if r.domains, err = vault.RegisterKeyspace(r.storage, graphDomainBucket, graphBytesCodec{}); err != nil {
		return err
	}
	if r.authority, err = vault.RegisterKeyspace(r.storage, graphAuthorityBucket, graphBytesCodec{}); err != nil {
		return err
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
	var current checkpointRecord
	if err := r.storage.View(ctx, func(tx *vault.Txn) error {
		var err error
		current, _, err = r.records.Get(tx, checkpointKey)
		return err
	}); err != nil {
		return err
	}
	slot := 1
	if current.Checkpoint.GraphSlot == 1 {
		slot = 2
	}
	for start := 0; start < len(checkpoint.Graph.Domains); start += graphChunkEntries {
		end := min(start+graphChunkEntries, len(checkpoint.Graph.Domains))
		var names, authority []byte
		for _, domain := range checkpoint.Graph.Domains[start:end] {
			if !validCheckpointDomain(domain) {
				return fmt.Errorf("invalid graph domain %q", domain)
			}
			names = binary.BigEndian.AppendUint16(names, uint16(len(domain)))
			names = append(names, domain...)
			evidence := checkpoint.Authority[domain]
			authority = binary.BigEndian.AppendUint64(authority, math.Float64bits(evidence.Score))
			authority = binary.BigEndian.AppendUint64(authority, math.Float64bits(evidence.Confidence))
		}
		key := graphSlotKey(slot, start/graphChunkEntries)
		if err := r.storage.Update(ctx, func(tx *vault.Txn) error {
			if err := r.domains.Put(tx, key, names); err != nil {
				return err
			}
			return r.authority.Put(tx, key, authority)
		}); err != nil {
			return err
		}
	}
	for start := 0; start < len(checkpoint.Graph.Edges); start += graphChunkEntries {
		end := min(start+graphChunkEntries, len(checkpoint.Graph.Edges))
		var data []byte
		for _, edge := range checkpoint.Graph.Edges[start:end] {
			data = appendDomainEdge(data, edge)
		}
		if err := r.storage.Update(ctx, func(tx *vault.Txn) error {
			return r.edges.Put(tx, graphSlotKey(slot, start/graphChunkEntries), data)
		}); err != nil {
			return err
		}
	}
	checkpoint.GraphSlot = slot
	checkpoint.GraphDomains = len(checkpoint.Graph.Domains)
	checkpoint.GraphEdges = len(checkpoint.Graph.Edges)
	checkpoint.Authority = hostrank.AuthorityTable{}
	checkpoint.Citations = []hostrank.Citation{}
	return nil
}

func (r *CheckpointRepository) loadDomainGraph(ctx context.Context, checkpoint *Checkpoint) error {
	if checkpoint.GraphSlot < 1 || checkpoint.GraphSlot > 2 || checkpoint.GraphDomains < 0 || checkpoint.GraphDomains > maximumGraphDomains || checkpoint.GraphEdges < 0 || checkpoint.GraphEdges > maximumGraphEdges {
		return fmt.Errorf("invalid domain graph checkpoint")
	}
	graph := hostrank.DomainGraph{Domains: make([]string, 0, checkpoint.GraphDomains), Edges: make([]hostrank.DomainEdge, 0, checkpoint.GraphEdges)}
	authority := make(hostrank.AuthorityTable, checkpoint.GraphDomains)
	for start := 0; start < checkpoint.GraphDomains; start += graphChunkEntries {
		key := graphSlotKey(checkpoint.GraphSlot, start/graphChunkEntries)
		var names, values []byte
		if err := r.storage.View(ctx, func(tx *vault.Txn) error {
			var found bool
			var err error
			if names, found, err = r.domains.Get(tx, key); err != nil {
				return fmt.Errorf("read graph domains: %w", err)
			} else if !found {
				return fmt.Errorf("graph domains are missing")
			}
			if values, found, err = r.authority.Get(tx, key); err != nil {
				return fmt.Errorf("read graph authority: %w", err)
			} else if !found {
				return fmt.Errorf("graph authority is missing")
			}
			return nil
		}); err != nil {
			return err
		}
		for range min(graphChunkEntries, checkpoint.GraphDomains-start) {
			if len(names) < 2 || len(values) < 16 {
				return fmt.Errorf("invalid graph domain chunk")
			}
			length := int(binary.BigEndian.Uint16(names))
			names = names[2:]
			if length == 0 || length > len(names) {
				return fmt.Errorf("invalid graph domain length")
			}
			domain := string(names[:length])
			names = names[length:]
			graph.Domains = append(graph.Domains, domain)
			authority[domain] = hostrank.AuthorityEvidence{Score: math.Float64frombits(binary.BigEndian.Uint64(values)), Confidence: math.Float64frombits(binary.BigEndian.Uint64(values[8:]))}
			values = values[16:]
		}
		if len(names) != 0 || len(values) != 0 {
			return fmt.Errorf("invalid graph domain chunk size")
		}
	}
	for start := 0; start < checkpoint.GraphEdges; start += graphChunkEntries {
		var data []byte
		if err := r.storage.View(ctx, func(tx *vault.Txn) error {
			var found bool
			var err error
			data, found, err = r.edges.Get(tx, graphSlotKey(checkpoint.GraphSlot, start/graphChunkEntries))
			if err != nil {
				return fmt.Errorf("read graph edges: %w", err)
			}
			if !found {
				return fmt.Errorf("graph edges are missing")
			}
			return nil
		}); err != nil {
			return err
		}
		if len(data) != min(graphChunkEntries, checkpoint.GraphEdges-start)*10 {
			return fmt.Errorf("invalid graph edge chunk size")
		}
		for len(data) > 0 {
			graph.Edges = append(graph.Edges, readDomainEdge(data))
			data = data[10:]
		}
	}
	if err := validateDomainGraph(graph, authority); err != nil {
		return err
	}
	checkpoint.Graph = graph
	checkpoint.Authority = authority
	return nil
}

func validateDomainGraph(graph hostrank.DomainGraph, authority hostrank.AuthorityTable) error {
	if len(graph.Domains) > maximumGraphDomains || len(graph.Edges) > maximumGraphEdges {
		return fmt.Errorf("domain graph exceeds collection limits")
	}
	if len(authority) != len(graph.Domains) {
		return fmt.Errorf("domain graph authority does not match domains")
	}
	seen := make(map[string]struct{}, len(graph.Domains))
	for _, domain := range graph.Domains {
		if !validCheckpointDomain(domain) {
			return fmt.Errorf("invalid graph domain %q", domain)
		}
		if _, found := seen[domain]; found {
			return fmt.Errorf("duplicate graph domain %q", domain)
		}
		seen[domain] = struct{}{}
		if _, found := authority[domain]; !found {
			return fmt.Errorf("domain graph authority is missing")
		}
	}
	if err := validateAuthority(authority); err != nil {
		return err
	}
	for index, edge := range graph.Edges {
		if int(edge.Source) >= len(graph.Domains) || int(edge.Target) >= len(graph.Domains) || edge.Source == edge.Target || edge.FullPages == 0 && edge.WeakPages == 0 || int(edge.FullPages)+int(edge.WeakPages) > hostrank.MaximumSourcePagesPerDomain || index > 0 && !edgeBefore(graph.Edges[index-1], edge) {
			return fmt.Errorf("invalid domain graph edge")
		}
	}
	return nil
}

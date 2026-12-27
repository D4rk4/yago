package corpussignals

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/boltvault"
	"github.com/D4rk4/yago/yagonode/internal/hostrank"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func graphCheckpoint(size int, suffix string) Checkpoint {
	checkpoint := validCheckpoint()
	checkpoint.Graph = hostrank.DomainGraph{
		Domains: make([]string, size),
		Edges:   make([]hostrank.DomainEdge, 0, size-1),
	}
	values := make(map[string]hostrank.AuthorityEvidence, size)
	for index := range size {
		domain := fmt.Sprintf("d%08d.%s", index, suffix)
		checkpoint.Graph.Domains[index] = domain
		values[domain] = hostrank.AuthorityEvidence{Score: 0.5, Confidence: 0.5}
		if index > 0 {
			checkpoint.Graph.Edges = append(
				checkpoint.Graph.Edges,
				hostrank.DomainEdge{Source: uint32(index - 1), Target: uint32(index), FullPages: 1},
			)
		}
	}
	checkpoint.Authority = authorityFixture(values)
	checkpoint.Citations = []hostrank.Citation{}
	return checkpoint
}

func TestDomainGraphCheckpointMigratesLegacyAndRefusesLegacyRollback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "signals.db")
	storage, err := boltvault.Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	legacy := validCheckpoint()
	if err := repository.Replace(t.Context(), legacy); err != nil {
		t.Fatal(err)
	}
	loaded, found, err := repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(loaded, legacy) {
		t.Fatalf("legacy load = %#v, %t, %v", loaded, found, err)
	}
	want := graphCheckpoint(3, "example")
	if err := repository.Replace(t.Context(), want); err != nil {
		t.Fatal(err)
	}
	var raw vault.BucketPage
	if err := storage.View(t.Context(), func(tx *vault.Txn) error {
		var readErr error
		raw, readErr = tx.ReadBucketPage(checkpointBucket, nil, 1)
		if readErr != nil {
			return fmt.Errorf("read checkpoint record: %w", readErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var record struct {
		Format string `json:"format"`
	}
	if len(raw.Entries) != 1 || json.Unmarshal(raw.Entries[0].Value, &record) != nil ||
		record.Format != graphCheckpointFormat ||
		record.Format == checkpointFormat {
		t.Fatalf("legacy format check accepted graph record: %#v", record)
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
	loaded, found, err = repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(loaded.Graph, want.Graph) ||
		!reflect.DeepEqual(loaded.Authority, want.Authority) {
		t.Fatalf("graph load = %#v, %t, %v", loaded, found, err)
	}
	if err := repository.Replace(t.Context(), legacy); err != nil {
		t.Fatal(err)
	}
	loaded, found, err = repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(loaded, legacy) {
		t.Fatalf("legacy rebuild = %#v, %t, %v", loaded, found, err)
	}
}

func TestDomainGraphCheckpointRejectsMissingAuthoritySlot(t *testing.T) {
	checkpoint := graphCheckpoint(3, "example")
	checkpoint.GraphSlot = 1
	checkpoint.GraphDomains = len(checkpoint.Graph.Domains)
	checkpoint.GraphEdges = len(checkpoint.Graph.Edges)
	checkpoint.Authority = hostrank.EmptyAuthorityTable()
	record := checkpointRecord{Format: graphCheckpointFormat, Checkpoint: checkpoint}
	if err := validateCheckpointRecord(record); err == nil {
		t.Fatal("graph checkpoint without an authority slot was accepted")
	}
	record.Checkpoint.AuthoritySlot = 1
	if err := validateCheckpointRecord(record); err != nil {
		t.Fatalf("graph checkpoint with an authority slot was refused: %v", err)
	}
	record.Checkpoint.GraphSlot = 0
	if err := validateCheckpointRecord(record); err == nil {
		t.Fatal("graph checkpoint without a graph slot was accepted")
	}
}

func TestDomainGraphCheckpointRejectsUnsortedNamesAndRebuilds(t *testing.T) {
	storage, err := boltvault.Open(filepath.Join(t.TempDir(), "signals.db"), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	original := graphCheckpoint(3, "example")
	if err := repository.Replace(t.Context(), original); err != nil {
		t.Fatal(err)
	}
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		var names, edges, values []byte
		for _, index := range []int{2, 0, 1} {
			domain := original.Graph.Domains[index]
			names = binary.BigEndian.AppendUint16(names, uint16(len(domain)))
			names = append(names, domain...)
			values = binary.BigEndian.AppendUint64(values, math.Float64bits(0.5))
			values = binary.BigEndian.AppendUint64(values, math.Float64bits(0.5))
		}
		edges = appendDomainEdge(edges, hostrank.DomainEdge{Source: 1, Target: 2, FullPages: 1})
		edges = appendDomainEdge(edges, hostrank.DomainEdge{Source: 2, Target: 0, FullPages: 1})
		if err := repository.domains.Put(tx, graphSlotKey(1, 0), names); err != nil {
			return fmt.Errorf("write test domains: %w", err)
		}
		if err := repository.authority.Put(tx, graphSlotKey(1, 0), values); err != nil {
			return fmt.Errorf("write test authority: %w", err)
		}
		if err := repository.edges.Put(tx, graphSlotKey(1, 0), edges); err != nil {
			return fmt.Errorf("write test edges: %w", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, found, err := repository.Load(t.Context()); err == nil || found {
		t.Fatalf("unsorted checkpoint was accepted: %t, %v", found, err)
	}
	if err := repository.Replace(t.Context(), original); err != nil {
		t.Fatalf("rebuild after unsorted checkpoint: %v", err)
	}
	loaded, found, err := repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(loaded.Graph, original.Graph) ||
		!reflect.DeepEqual(loaded.Authority, original.Authority) {
		t.Fatalf("rebuilt checkpoint = %#v, %t, %v", loaded, found, err)
	}
}

func TestDomainGraphCheckpointRefusesInvalidMetadataBeforePublication(t *testing.T) {
	storage, err := boltvault.Open(filepath.Join(t.TempDir(), "signals.db"), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	original := graphCheckpoint(3, "example")
	if err := repository.Replace(t.Context(), original); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		invalid := graphCheckpoint(3, "test")
		invalid.Spelling = nil
		if err := repository.Replace(t.Context(), invalid); err == nil {
			t.Fatal("invalid checkpoint was accepted")
		}
	}
	names := graphBucketKeys(t, storage, graphDomainBucket)
	if len(names) != 1 || int(names[0][0]) != 1 {
		t.Fatalf("invalid metadata wrote inactive graph chunks: %v", names)
	}
	loaded, found, err := repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(loaded.Graph, original.Graph) {
		t.Fatalf("graph after rejection = %#v, %t, %v", loaded.Graph, found, err)
	}
}

func TestDomainGraphCheckpointRejectsInvalidGraph(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Checkpoint)
	}{
		{"missing authority", func(c *Checkpoint) {
			c.Authority = authorityFixture(map[string]hostrank.AuthorityEvidence{
				c.Graph.Domains[1]: {}, c.Graph.Domains[2]: {},
			})
		}},
		{"unknown authority", func(c *Checkpoint) {
			c.Authority = authorityFixture(map[string]hostrank.AuthorityEvidence{
				"other.test": {}, c.Graph.Domains[1]: {}, c.Graph.Domains[2]: {},
			})
		}},
		{"invalid domain", func(c *Checkpoint) { c.Graph.Domains[0] = "UPPER.test" }},
		{"duplicate domain", func(c *Checkpoint) { c.Graph.Domains[0] = c.Graph.Domains[1] }},
		{
			"invalid score",
			func(c *Checkpoint) {
				c.Authority = authorityFixture(map[string]hostrank.AuthorityEvidence{
					c.Graph.Domains[0]: {
						Score: math.NaN(),
					},
					c.Graph.Domains[1]: {},
					c.Graph.Domains[2]: {},
				})
			},
		},
		{"source out of range", func(c *Checkpoint) { c.Graph.Edges[0].Source = 3 }},
		{"target out of range", func(c *Checkpoint) { c.Graph.Edges[0].Target = 3 }},
		{"internal", func(c *Checkpoint) { c.Graph.Edges[0].Target = c.Graph.Edges[0].Source }},
		{"empty", func(c *Checkpoint) { c.Graph.Edges[0].FullPages = 0 }},
		{
			"over eight",
			func(c *Checkpoint) { c.Graph.Edges[0].FullPages = 8; c.Graph.Edges[0].WeakPages = 1 },
		},
		{"duplicate edge", func(c *Checkpoint) { c.Graph.Edges[1] = c.Graph.Edges[0] }},
		{
			"unsorted edge",
			func(c *Checkpoint) { c.Graph.Edges[0], c.Graph.Edges[1] = c.Graph.Edges[1], c.Graph.Edges[0] },
		},
	}
	storage, err := boltvault.Open(filepath.Join(t.TempDir(), "signals.db"), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	valid := graphCheckpoint(3, "example")
	if err := repository.Replace(t.Context(), valid); err != nil {
		t.Fatal(err)
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			invalid := graphCheckpoint(3, "test")
			testCase.mutate(&invalid)
			if err := repository.Replace(t.Context(), invalid); err == nil {
				t.Fatal("invalid graph was accepted")
			}
			loaded, found, err := repository.Load(t.Context())
			if err != nil || !found || !reflect.DeepEqual(loaded.Graph, valid.Graph) {
				t.Fatalf("graph after rejection = %#v, %t, %v", loaded.Graph, found, err)
			}
		})
	}
}

func TestDomainGraphCheckpointRebuildsAfterCorruptPointer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "signals.db")
	storage, err := boltvault.Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := vault.Register(storage, checkpointBucket, rawCheckpointCodec{})
	if err != nil {
		t.Fatal(err)
	}
	if err := storage.Update(
		t.Context(),
		func(tx *vault.Txn) error { return raw.Put(tx, checkpointKey, []byte("{")) },
	); err != nil {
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
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := repository.Load(t.Context()); !errors.Is(err, vault.ErrCorruptValue) {
		t.Fatalf("corrupt load error = %v", err)
	}
	want := graphCheckpoint(3, "example")
	if err := repository.Replace(t.Context(), want); err != nil {
		t.Fatalf("rebuild after corrupt pointer: %v", err)
	}
	loaded, found, err := repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(loaded.Graph, want.Graph) {
		t.Fatalf("rebuilt load = %#v, %t, %v", loaded.Graph, found, err)
	}
}

type graphCancelContext struct {
	context.Context
	cancel    context.CancelFunc
	remaining int
}

func (c *graphCancelContext) Err() error {
	c.remaining--
	if c.remaining == 0 {
		c.cancel()
	}
	if err := c.Context.Err(); err != nil {
		return fmt.Errorf("checkpoint context: %w", err)
	}
	return nil
}

func TestDomainGraphCheckpointInterruptedWriteKeepsPreviousSlot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "signals.db")
	storage, err := boltvault.Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	previous := graphCheckpoint(3, "example")
	if err := repository.Replace(t.Context(), previous); err != nil {
		t.Fatal(err)
	}
	replacement := graphCheckpoint(graphChunkEntries+1, "test")
	interruptGraphReplacement(t, storage, repository, replacement)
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
	if err != nil || !found || !reflect.DeepEqual(loaded.Graph, previous.Graph) ||
		!reflect.DeepEqual(loaded.Authority, previous.Authority) {
		t.Fatalf("load after interruption = %#v, %t, %v", loaded.Graph, found, err)
	}
	if err := repository.Replace(t.Context(), replacement); err != nil {
		t.Fatal(err)
	}
	loaded, found, err = repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(loaded.Graph, replacement.Graph) {
		t.Fatalf("load after retry = %#v, %t, %v", loaded.Graph, found, err)
	}
}

func interruptGraphReplacement(
	t *testing.T,
	storage *vault.Vault,
	repository *CheckpointRepository,
	replacement Checkpoint,
) {
	t.Helper()
	partial := false
	for checks := 1; checks < 40 && !partial; checks++ {
		base, cancel := context.WithCancel(t.Context())
		ctx := &graphCancelContext{Context: base, cancel: cancel, remaining: checks}
		err := repository.Replace(ctx, replacement)
		cancel()
		if err == nil {
			t.Fatal("replacement completed before interruption")
		}
		if err := storage.View(t.Context(), func(tx *vault.Txn) error {
			_, partial, err = repository.domains.Get(tx, graphSlotKey(2, 0))
			if err != nil {
				return fmt.Errorf("read replacement domain chunk: %w", err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if !partial {
		t.Fatal("interruption did not leave an inactive chunk")
	}
}

func graphCheckpointMatches(actual Checkpoint, expected ...Checkpoint) bool {
	for _, checkpoint := range expected {
		if reflect.DeepEqual(actual.Graph, checkpoint.Graph) &&
			reflect.DeepEqual(actual.Authority, checkpoint.Authority) {
			return true
		}
	}
	return false
}

func TestDomainGraphCheckpointConcurrentReplacement(t *testing.T) {
	storage, err := boltvault.Open(filepath.Join(t.TempDir(), "signals.db"), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	first, second := graphCheckpoint(4, "example"), graphCheckpoint(5, "test")
	if err := repository.Replace(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	var readers sync.WaitGroup
	for range 4 {
		readers.Go(func() {
			for range 20 {
				loaded, found, err := repository.Load(t.Context())
				if err != nil || !found || !graphCheckpointMatches(loaded, first, second) {
					t.Errorf("mixed checkpoint = %#v, %t, %v", loaded.Graph, found, err)
					return
				}
			}
		})
	}
	for index := range 20 {
		checkpoint := first
		if index%2 == 0 {
			checkpoint = second
		}
		if err := repository.Replace(t.Context(), checkpoint); err != nil {
			t.Fatal(err)
		}
	}
	readers.Wait()
}

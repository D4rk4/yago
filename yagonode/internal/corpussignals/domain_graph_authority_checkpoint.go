package corpussignals

import (
	"context"
	"encoding/binary"
	"fmt"
	"log/slog"
	"math"

	"github.com/D4rk4/yago/yagonode/internal/hostrank"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func (r *CheckpointRepository) ReplaceAuthority(ctx context.Context, checkpoint Checkpoint) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	var current checkpointRecord
	var found bool
	if err := r.storage.View(ctx, func(tx *vault.Txn) error {
		var err error
		current, found, err = r.records.Get(tx, checkpointKey)
		if err != nil {
			return fmt.Errorf("read current graph checkpoint: %w", err)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("load current graph checkpoint: %w", err)
	}
	if err := validateAuthorityGeneration(checkpoint, current.Checkpoint, found); err != nil {
		return err
	}
	if err := validateDomainGraph(checkpoint.Graph, checkpoint.Authority); err != nil {
		return err
	}
	header := checkpoint
	header.Authority = hostrank.EmptyAuthorityTable()
	header.Citations = []hostrank.Citation{}
	if err := validateCheckpointRecord(
		checkpointRecord{Format: graphCheckpointFormat, Checkpoint: header},
	); err != nil {
		return err
	}
	slot := 3 - current.Checkpoint.AuthoritySlot
	if err := r.writeGraphAuthority(ctx, checkpoint, slot); err != nil {
		return err
	}
	checkpoint.AuthoritySlot = slot
	checkpoint.Generation++
	checkpoint.Authority = hostrank.EmptyAuthorityTable()
	checkpoint.Citations = []hostrank.Citation{}
	record := checkpointRecord{Format: graphCheckpointFormat, Checkpoint: checkpoint}
	if err := r.storage.Update(ctx, func(tx *vault.Txn) error {
		if err := r.records.Put(tx, checkpointKey, record); err != nil {
			return fmt.Errorf("write authority checkpoint: %w", err)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("persist authority checkpoint: %w", err)
	}
	r.cleanPublishedGraphChunks(ctx, checkpoint)
	return nil
}

func validateAuthorityGeneration(checkpoint, current Checkpoint, found bool) error {
	if !found || !sameGraphGeneration(checkpoint, current) {
		return fmt.Errorf("domain graph checkpoint changed")
	}
	if checkpoint.Generation == ^uint64(0) {
		return fmt.Errorf("domain graph generation is exhausted")
	}
	return nil
}

func sameGraphGeneration(checkpoint, current Checkpoint) bool {
	return checkpoint.GraphSlot != 0 && checkpoint.GraphSlot == current.GraphSlot &&
		checkpoint.GraphDomains == current.GraphDomains && checkpoint.GraphEdges == current.GraphEdges &&
		checkpoint.AuthoritySlot == current.AuthoritySlot && checkpoint.Generation == current.Generation &&
		checkpoint.CompletedAtUnixMilli == current.CompletedAtUnixMilli
}

func (r *CheckpointRepository) writeGraphAuthority(
	ctx context.Context,
	checkpoint Checkpoint,
	slot int,
) error {
	ordinal := 0
	var values []byte
	var writeErr error
	checkpoint.Authority.Each(func(_ string, evidence hostrank.AuthorityEvidence) {
		if writeErr != nil {
			return
		}
		values = binary.BigEndian.AppendUint64(values, math.Float64bits(evidence.Score))
		values = binary.BigEndian.AppendUint64(values, math.Float64bits(evidence.Confidence))
		if len(values) == graphChunkEntries*16 {
			writeErr = r.writeGraphAuthorityChunk(ctx, slot, ordinal, values)
			ordinal++
			values = nil
		}
	})
	if writeErr != nil {
		return writeErr
	}
	if len(values) > 0 {
		return r.writeGraphAuthorityChunk(ctx, slot, ordinal, values)
	}
	return nil
}

func (r *CheckpointRepository) writeGraphAuthorityChunk(
	ctx context.Context, slot, ordinal int, values []byte,
) error {
	if err := r.storage.Update(ctx, func(tx *vault.Txn) error {
		if err := r.authority.Put(tx, graphSlotKey(slot, ordinal), values); err != nil {
			return fmt.Errorf("write authority chunk: %w", err)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("persist authority chunk: %w", err)
	}
	return nil
}

const graphCleanupFailedMessage = "obsolete domain graph cleanup failed"

func (r *CheckpointRepository) cleanPublishedGraphChunks(
	ctx context.Context,
	checkpoint Checkpoint,
) {
	if err := r.cleanGraphChunks(ctx, checkpoint); err != nil {
		slog.WarnContext(ctx, graphCleanupFailedMessage, slog.Any("error", err))
	}
}

func (r *CheckpointRepository) cleanGraphChunks(ctx context.Context, checkpoint Checkpoint) error {
	for _, collection := range []graphChunkCollection{
		{graphDomainBucket, r.domains, checkpoint.GraphSlot, checkpoint.GraphDomains},
		{graphEdgeBucket, r.edges, checkpoint.GraphSlot, checkpoint.GraphEdges},
		{graphAuthorityBucket, r.authority, checkpoint.AuthoritySlot, checkpoint.GraphDomains},
	} {
		if err := r.cleanGraphCollection(ctx, collection); err != nil {
			return err
		}
	}
	return nil
}

type graphChunkCollection struct {
	name    vault.Name
	records *vault.Keyspace[[]byte]
	slot    int
	count   int
}

func (r *CheckpointRepository) cleanGraphCollection(
	ctx context.Context,
	collection graphChunkCollection,
) error {
	chunks := (collection.count + graphChunkEntries - 1) / graphChunkEntries
	var after vault.Key
	for {
		var page vault.BucketKeyPage
		if err := r.storage.View(ctx, func(tx *vault.Txn) error {
			var err error
			page, err = tx.ReadBucketKeyPage(collection.name, after, 256)
			if err != nil {
				return fmt.Errorf("read graph chunk keys: %w", err)
			}
			return nil
		}); err != nil {
			return fmt.Errorf("list graph chunks: %w", err)
		}
		if len(page.Keys) == 0 {
			break
		}
		obsolete := obsoleteGraphChunks(page.Keys, collection.slot, chunks)
		if err := r.deleteGraphChunks(ctx, collection.records, obsolete); err != nil {
			return err
		}
		if !page.More {
			break
		}
		after = page.Keys[len(page.Keys)-1]
	}
	return nil
}

func obsoleteGraphChunks(keys []vault.Key, slot, chunks int) []vault.Key {
	var obsolete []vault.Key
	for _, key := range keys {
		if len(key) != 5 || int(key[0]) != slot || int(binary.BigEndian.Uint32(key[1:])) >= chunks {
			obsolete = append(obsolete, key)
		}
	}
	return obsolete
}

func (r *CheckpointRepository) deleteGraphChunks(
	ctx context.Context,
	records *vault.Keyspace[[]byte],
	keys []vault.Key,
) error {
	if len(keys) == 0 {
		return nil
	}
	if err := r.storage.Update(ctx, func(tx *vault.Txn) error {
		for _, key := range keys {
			if _, err := records.Delete(tx, key); err != nil {
				return fmt.Errorf("delete graph chunk: %w", err)
			}
		}
		return nil
	}); err != nil {
		return fmt.Errorf("delete graph chunks: %w", err)
	}
	return nil
}

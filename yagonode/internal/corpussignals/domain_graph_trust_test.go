package corpussignals

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/boltvault"
	"github.com/D4rk4/yago/yagonode/internal/hostrank"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func graphBucketKeys(t *testing.T, storage *vault.Vault, name vault.Name) []vault.Key {
	t.Helper()
	var keys []vault.Key
	var after vault.Key
	for {
		var page vault.BucketKeyPage
		if err := storage.View(t.Context(), func(tx *vault.Txn) error {
			var err error
			page, err = tx.ReadBucketKeyPage(name, after, 256)
			if err != nil {
				return fmt.Errorf("read graph chunk keys: %w", err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, page.Keys...)
		if !page.More {
			return keys
		}
		after = page.Keys[len(page.Keys)-1]
	}
}

func TestGraphTrustChangeKeepsGraphChunks(t *testing.T) {
	storage, err := boltvault.Open(filepath.Join(t.TempDir(), "graph.db"), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	original := graphCheckpoint(graphChunkEntries+1, "example")
	if err := repository.Replace(t.Context(), original); err != nil {
		t.Fatal(err)
	}
	names := graphBucketKeys(t, storage, graphDomainBucket)
	edges := graphBucketKeys(t, storage, graphEdgeBucket)
	loaded, found, err := repository.Load(t.Context())
	if err != nil || !found {
		t.Fatalf("load = %t, %v", found, err)
	}
	loaded.TrustDomains = []string{"d00000000.example"}
	loaded.TrustBlend = 0.5
	loaded.Authority, err = hostrank.ComputeGraphAuthority(
		t.Context(),
		loaded.Graph,
		hostrank.DomainOptions{TrustedDomains: loaded.TrustDomains, TrustBlend: loaded.TrustBlend},
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := repository.ReplaceAuthority(t.Context(), loaded); err != nil {
		t.Fatal(err)
	}
	if got := graphBucketKeys(t, storage, graphDomainBucket); !reflect.DeepEqual(got, names) {
		t.Fatalf("domain chunks changed: %v, want %v", got, names)
	}
	if got := graphBucketKeys(t, storage, graphEdgeBucket); !reflect.DeepEqual(got, edges) {
		t.Fatalf("edge chunks changed: %v, want %v", got, edges)
	}
	current, found, err := repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(current.Graph, original.Graph) ||
		!reflect.DeepEqual(current.Authority, loaded.Authority) ||
		current.TrustBlend != 0.5 {
		t.Fatalf("trust checkpoint = %#v, %t, %v", current, found, err)
	}
	if err := repository.ReplaceAuthority(t.Context(), loaded); err == nil {
		t.Fatal("stale authority slot was accepted")
	}
	assertInterruptedGraphAfterTrust(t, storage, repository, current)
}

func assertInterruptedGraphAfterTrust(
	t *testing.T,
	storage *vault.Vault,
	repository *CheckpointRepository,
	current Checkpoint,
) {
	t.Helper()
	replacement := graphCheckpoint(graphChunkEntries+1, "test")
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
			_, partial, err = repository.domains.Get(tx, graphSlotKey(3-current.GraphSlot, 0))
			if err != nil {
				return fmt.Errorf("read replacement domain chunk: %w", err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if !partial {
		t.Fatal("replacement did not reach an inactive chunk")
	}
	after, found, err := repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(after.Graph, current.Graph) ||
		!reflect.DeepEqual(after.Authority, current.Authority) {
		t.Fatalf("interrupted graph after trust change = %#v, %t, %v", after, found, err)
	}
}

func TestGraphTrustRefusesEarlierAuthorityGeneration(t *testing.T) {
	storage, err := boltvault.Open(filepath.Join(t.TempDir(), "graph.db"), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	if err := repository.Replace(t.Context(), graphCheckpoint(3, "example")); err != nil {
		t.Fatal(err)
	}
	first, found, err := repository.Load(t.Context())
	if err != nil || !found {
		t.Fatalf("initial checkpoint = %t, %v", found, err)
	}
	for _, blend := range []float64{0.3, 0.6} {
		current, exists, loadErr := repository.Load(t.Context())
		if loadErr != nil || !exists {
			t.Fatalf("load = %t, %v", exists, loadErr)
		}
		current.TrustBlend = blend
		if err := repository.ReplaceAuthority(t.Context(), current); err != nil {
			t.Fatal(err)
		}
	}
	if err := repository.ReplaceAuthority(t.Context(), first); err == nil {
		t.Fatal("earlier authority generation was accepted")
	}
	current, found, err := repository.Load(t.Context())
	if err != nil || !found || current.TrustBlend != 0.6 {
		t.Fatalf("checkpoint after stale update = %#v, %t, %v", current, found, err)
	}
}

func TestGraphCheckpointRefusesExhaustedGeneration(t *testing.T) {
	storage, err := boltvault.Open(filepath.Join(t.TempDir(), "graph.db"), 0)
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
		record, found, readErr := repository.records.Get(tx, checkpointKey)
		if readErr != nil || !found {
			return fmt.Errorf("read checkpoint: found=%t error=%w", found, readErr)
		}
		record.Checkpoint.Generation = ^uint64(0)
		if writeErr := repository.records.Put(tx, checkpointKey, record); writeErr != nil {
			return fmt.Errorf("write checkpoint generation: %w", writeErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	current, found, err := repository.Load(t.Context())
	if err != nil || !found || current.Generation != ^uint64(0) {
		t.Fatalf("exhausted checkpoint = %t, %v", found, err)
	}
	if err := repository.ReplaceAuthority(t.Context(), current); err == nil {
		t.Fatal("authority update accepted an exhausted generation")
	}
	if err := repository.Replace(t.Context(), graphCheckpoint(3, "test")); err == nil {
		t.Fatal("graph update accepted an exhausted generation")
	}
	after, found, err := repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(after, current) {
		t.Fatalf("exhausted checkpoint changed: %t, %v", found, err)
	}
	for _, name := range []vault.Name{graphDomainBucket, graphEdgeBucket, graphAuthorityBucket} {
		if keys := graphBucketKeys(t, storage, name); len(keys) != 1 {
			t.Fatalf("exhausted generation wrote inactive %s chunks: %v", name, keys)
		}
	}
}

func TestGraphTrustRefusesInvalidMetadataBeforePublication(t *testing.T) {
	storage, err := boltvault.Open(filepath.Join(t.TempDir(), "graph.db"), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	if err := repository.Replace(t.Context(), graphCheckpoint(3, "example")); err != nil {
		t.Fatal(err)
	}
	checkpoint, found, err := repository.Load(t.Context())
	if err != nil || !found {
		t.Fatalf("load = %t, %v", found, err)
	}
	checkpoint.Spelling = nil
	if err := repository.ReplaceAuthority(t.Context(), checkpoint); err == nil {
		t.Fatal("invalid trust checkpoint was accepted")
	}
	keys := graphBucketKeys(t, storage, graphAuthorityBucket)
	if len(keys) != 1 || int(keys[0][0]) != checkpoint.AuthoritySlot {
		t.Fatalf("invalid trust checkpoint wrote inactive chunks: %v", keys)
	}
}

func TestGraphCheckpointRemovesObsoleteChunks(t *testing.T) {
	storage, err := boltvault.Open(filepath.Join(t.TempDir(), "graph.db"), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	large := graphCheckpoint(graphChunkEntries*2+1, "example")
	small := graphCheckpoint(3, "test")
	if err := repository.Replace(t.Context(), large); err != nil {
		t.Fatal(err)
	}
	if err := repository.Replace(t.Context(), small); err != nil {
		t.Fatal(err)
	}
	for _, name := range []vault.Name{graphDomainBucket, graphEdgeBucket, graphAuthorityBucket} {
		if got := graphBucketKeys(t, storage, name); len(got) != 1 {
			t.Fatalf("%s retained obsolete chunks: %v", name, got)
		}
	}
	first, err := storage.UsedBytes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for range 4 {
		if err := repository.Replace(t.Context(), small); err != nil {
			t.Fatal(err)
		}
	}
	last, err := storage.UsedBytes(t.Context())
	if err != nil || last > first+64*1024 {
		t.Fatalf("live bytes grew: first=%d last=%d error=%v", first, last, err)
	}
	loaded, found, err := repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(loaded.Graph, small.Graph) {
		t.Fatalf("small checkpoint = %#v, %t, %v", loaded.Graph, found, err)
	}
}

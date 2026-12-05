package boltvault

import (
	"context"
	"errors"
	"fmt"
	"testing"

	bolt "go.etcd.io/bbolt"
	bolterrors "go.etcd.io/bbolt/errors"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestUpdateCommitsOnlyPendingWrites(t *testing.T) {
	db := openTestBolt(t)
	storage := &engine{db: db}
	generation := boltGeneration(t, db)
	if err := storage.Update(t.Context(), func(tx vault.EngineTxn) error {
		tx.Bucket("bucket").Get(vault.Key("missing"))
		return nil
	}); err != nil {
		t.Fatalf("read-only update: %v", err)
	}
	if got := boltGeneration(t, db); got != generation {
		t.Fatalf("empty update generation = %d, want %d", got, generation)
	}
	if err := storage.Update(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket("bucket").Put(vault.Key("key"), []byte("value"))
	}); err != nil {
		t.Fatalf("write update: %v", err)
	}
	if got := boltGeneration(t, db); got != generation+1 {
		t.Fatalf("write update generation = %d, want %d", got, generation+1)
	}
	if err := storage.Update(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket("bucket").Put(vault.Key("key"), []byte("value"))
	}); err != nil {
		t.Fatalf("identical update: %v", err)
	}
	if got := boltGeneration(t, db); got != generation+1 {
		t.Fatalf("identical update generation = %d, want %d", got, generation+1)
	}
	if err := db.View(func(tx *bolt.Tx) error {
		if got := string(tx.Bucket([]byte("bucket")).Get([]byte("key"))); got != "value" {
			t.Fatalf("stored value = %q", got)
		}
		return nil
	}); err != nil {
		t.Fatalf("read stored value: %v", err)
	}
	assertRollbackAndDelete(t, storage, db, generation)
}

func assertRollbackAndDelete(t *testing.T, storage *engine, db *bolt.DB, generation int) {
	t.Helper()
	failure := errors.New("reject update")
	if err := storage.Update(context.Background(), func(tx vault.EngineTxn) error {
		if err := tx.Bucket("bucket").Put(vault.Key("key"), []byte("discarded")); err != nil {
			return fmt.Errorf("store discarded value: %w", err)
		}
		return failure
	}); !errors.Is(err, failure) {
		t.Fatalf("failed update = %v, want %v", err, failure)
	}
	if got := boltGeneration(t, db); got != generation+1 {
		t.Fatalf("failed update generation = %d, want %d", got, generation+1)
	}
	if err := db.View(func(tx *bolt.Tx) error {
		if got := string(tx.Bucket([]byte("bucket")).Get([]byte("key"))); got != "value" {
			t.Fatalf("rolled back value = %q", got)
		}
		return nil
	}); err != nil {
		t.Fatalf("read rolled back value: %v", err)
	}
	if err := storage.View(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket("bucket").Put(vault.Key("key"), []byte("value"))
	}); !errors.Is(err, bolterrors.ErrTxNotWritable) {
		t.Fatalf("identical read-only write = %v, want %v", err, bolterrors.ErrTxNotWritable)
	}
	if err := storage.Update(t.Context(), func(tx vault.EngineTxn) error {
		return tx.Bucket("bucket").Delete(vault.Key("key"))
	}); err != nil {
		t.Fatalf("delete update: %v", err)
	}
	if got := boltGeneration(t, db); got != generation+2 {
		t.Fatalf("delete update generation = %d, want %d", got, generation+2)
	}
	if err := db.View(func(tx *bolt.Tx) error {
		if got := tx.Bucket([]byte("bucket")).Get([]byte("key")); got != nil {
			t.Fatalf("deleted value = %q", got)
		}
		return nil
	}); err != nil {
		t.Fatalf("read deleted value: %v", err)
	}
}

func boltGeneration(t *testing.T, db *bolt.DB) int {
	t.Helper()
	var generation int
	if err := db.View(func(tx *bolt.Tx) error {
		generation = tx.ID()
		return nil
	}); err != nil {
		t.Fatalf("read generation: %v", err)
	}
	return generation
}

package shardvault

import (
	"context"
	"errors"
	"fmt"
	"testing"

	bolt "go.etcd.io/bbolt"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const observationRecoveryBucket vault.Name = "crawl_url_observations"

var observationRecoveryKey = vault.Key("observation")

func TestObservationWriteRollsBackOnCollectionLengthFailure(t *testing.T) {
	storage, err := Open(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	records, err := vault.Register(storage, observationRecoveryBucket, vault.JSONCodec[string]{})
	if err != nil {
		t.Fatal(err)
	}
	original := storeCollectionLengthChanges
	storeCollectionLengthChanges = func(bucket *bolt.Bucket, key, value []byte) error {
		if string(key) == string(observationRecoveryBucket) {
			return errors.New("synthetic collection length failure")
		}
		return original(bucket, key, value)
	}
	t.Cleanup(func() { storeCollectionLengthChanges = original })
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		return records.Put(tx, observationRecoveryKey, "first")
	}); err == nil {
		t.Fatal("collection length failure was accepted")
	}
	storeCollectionLengthChanges = original
	assertObservationRecord(t, storage, records, "", false)
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		return records.Put(tx, observationRecoveryKey, "first")
	}); err != nil {
		t.Fatal(err)
	}
	assertObservationRecord(t, storage, records, "first", true)
}

func assertObservationRecord(
	t *testing.T,
	storage *vault.Vault,
	records *vault.Collection[string],
	want string,
	present bool,
) {
	t.Helper()
	if err := storage.View(context.Background(), func(tx *vault.Txn) error {
		got, found, err := records.Get(tx, observationRecoveryKey)
		if err != nil {
			return fmt.Errorf("read observation: %w", err)
		}
		if got != want || found != present {
			t.Fatalf("observation = %q, present = %t, want %q, %t", got, found, want, present)
		}
		length, err := records.Len(tx)
		if err != nil {
			return fmt.Errorf("read observation count: %w", err)
		}
		if length != boolObservationSize(present) {
			t.Fatalf("observation count = %d, present = %t", length, present)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func boolObservationSize(present bool) int {
	if present {
		return 1
	}
	return 0
}

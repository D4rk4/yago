package shardvault

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestIgnoredPresenceWriteContentionRetriesWithoutPartialCommit(t *testing.T) {
	storage, shards := openCollectionLengthTestVault(t)
	values, err := vault.Register[string](storage, "contended_docs", stringCodec{})
	if err != nil {
		t.Fatal(err)
	}
	kept, held := disjointCollectionKeys(t, shards, "contended_docs")
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		return values.Put(tx, kept, "original")
	}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	assertIgnoredPresenceWriteContention(t, ctx, storage, values, [2]vault.Key{kept, held})
	if err := storage.View(t.Context(), func(tx *vault.Txn) error {
		for _, key := range []vault.Key{kept, held} {
			value, found, err := values.Get(tx, key)
			if err != nil {
				return fmt.Errorf("read record: %w", err)
			}
			if !found || value != "updated" {
				return fmt.Errorf("record %q = %q, present %t", key, value, found)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	assertCollectionLength(t, storage, values, 2)
}

func assertIgnoredPresenceWriteContention(
	t *testing.T,
	ctx context.Context,
	storage *vault.Vault,
	values *vault.Collection[string],
	keys [2]vault.Key,
) {
	t.Helper()
	kept, held := keys[0], keys[1]
	holding := make(chan struct{})
	release := make(chan struct{})
	holder := make(chan error, 1)
	go func() {
		holder <- storage.Update(ctx, func(tx *vault.Txn) error {
			if err := values.Put(tx, held, "held"); err != nil {
				return fmt.Errorf("hold record: %w", err)
			}
			close(holding)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	select {
	case <-holding:
	case err := <-holder:
		t.Fatalf("holder failed: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("holder did not start")
	}

	var attempts atomic.Int32
	encountered := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- storage.Update(ctx, func(tx *vault.Txn) error {
			attempts.Add(1)
			if err := values.Put(tx, kept, "updated"); err != nil {
				return fmt.Errorf("write first record: %w", err)
			}
			if err := values.Put(tx, held, "updated"); err != nil && attempts.Load() == 1 {
				encountered <- struct{}{}
			}
			return nil
		})
	}()
	early := observeContendedPresenceWrite(t, encountered, done)
	close(release)
	awaitContentionResult(t, holder)
	if !early {
		awaitContentionResult(t, done)
	}
	if early || attempts.Load() < 2 {
		t.Fatalf("early commit = %t, attempts = %d", early, attempts.Load())
	}
}

func awaitContentionResult(t *testing.T, result <-chan error) {
	t.Helper()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("contended update did not finish")
	}
}

func observeContendedPresenceWrite(
	t *testing.T,
	encountered <-chan struct{},
	done <-chan error,
) bool {
	t.Helper()
	select {
	case <-encountered:
	case <-time.After(5 * time.Second):
		t.Fatal("contention was not observed")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("update returned early: %v", err)
		}
		return true
	case <-time.After(250 * time.Millisecond):
		return false
	}
}

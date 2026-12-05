package shardvault

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestPresenceWriteRetryWaitsForMissingShardCommit(t *testing.T) {
	shards, err := openEngine(filepath.Join(t.TempDir(), "vault"), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	storage, err := vaultOverEngine(shards)
	if err != nil {
		_ = shards.Close()
		t.Fatal(err)
	}
	var retryDone <-chan error
	var cancel context.CancelFunc
	savedCommit := commitTx
	t.Cleanup(func() {
		if cancel != nil {
			cancel()
		}
		if retryDone != nil {
			select {
			case <-retryDone:
			case <-time.After(5 * time.Second):
				t.Error("retry did not stop after cancellation")
				return
			}
		}
		commitTx = savedCommit
		if err := storage.Close(); err != nil {
			t.Errorf("close storage: %v", err)
		}
	})
	values, err := vault.Register[string](storage, "docs", stringCodec{})
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	kept, refused := disjointCollectionKeys(t, shards, "docs")
	refusedShard := shards.shards[shards.route("docs", refused)]
	failure := errors.New("commit refused")
	commitTx = func(tx *bolt.Tx) error {
		if tx.DB() == refusedShard {
			return failure
		}
		return savedCommit(tx)
	}
	if err := writePresencePair(
		t.Context(),
		storage,
		values,
		kept,
		refused,
	); !errors.Is(
		err,
		failure,
	) {
		t.Fatalf("partial write = %v, want %v", err, failure)
	}
	commitTx = savedCommit
	assertPresencePair(t, storage, values, [2]vault.Key{kept, refused}, false)

	ctx := t.Context()
	ctx, cancel = context.WithCancel(ctx)
	done := make(chan error, 1)
	retryDone = done
	arrived, release := make(chan struct{}), make(chan struct{})
	commitTx = func(tx *bolt.Tx) error {
		if tx.DB() == refusedShard {
			close(arrived)
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return savedCommit(tx)
	}
	go func() { done <- writePresencePair(ctx, storage, values, kept, refused) }()
	awaitPresenceRetry(t, arrived, release, done)
	retryDone = nil
	cancel()
	commitTx = savedCommit
	assertPresencePair(t, storage, values, [2]vault.Key{kept, refused}, true)
	assertPresencePairAfterReopen(t, storage, shards.dir, [2]vault.Key{kept, refused})
}

func awaitPresenceRetry(
	t *testing.T,
	arrived <-chan struct{},
	release chan<- struct{},
	done chan error,
) {
	t.Helper()
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("retry commit did not start")
	}
	select {
	case err := <-done:
		done <- err
		t.Fatalf("retry returned before commit: %v", err)
	default:
	}
	close(release)
	select {
	case err := <-done:
		if err != nil {
			done <- err
			t.Fatalf("retry: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("retry did not finish")
	}
}

func assertPresencePairAfterReopen(
	t *testing.T,
	storage *vault.Vault,
	dir string,
	keys [2]vault.Key,
) {
	t.Helper()
	if err := storage.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	reopened, err := Open(dir, 1<<20)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	values, err := vault.Register[string](reopened, "docs", stringCodec{})
	if err != nil {
		t.Fatalf("register after reopen: %v", err)
	}
	assertPresencePair(t, reopened, values, keys, true)
}

func writePresencePair(
	ctx context.Context,
	storage *vault.Vault,
	values *vault.Collection[string],
	kept, refused vault.Key,
) error {
	err := storage.Update(ctx, func(tx *vault.Txn) error {
		for _, key := range []vault.Key{kept, refused} {
			if err := values.Put(tx, key, string(key)); err != nil {
				return fmt.Errorf("put value: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("write pair: %w", err)
	}
	return nil
}

func assertPresencePair(
	t *testing.T,
	storage *vault.Vault,
	values *vault.Collection[string],
	keys [2]vault.Key,
	wantRefused bool,
) {
	t.Helper()
	err := storage.View(t.Context(), func(tx *vault.Txn) error {
		for _, record := range []struct {
			key  vault.Key
			want bool
		}{{keys[0], true}, {keys[1], wantRefused}} {
			value, found, err := values.Get(tx, record.key)
			if err != nil {
				return fmt.Errorf("read value: %w", err)
			}
			if found != record.want || (found && value != string(record.key)) {
				return fmt.Errorf(
					"value %q = %q, present %t; want present %t",
					record.key,
					value,
					found,
					record.want,
				)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := 1
	if wantRefused {
		want = 2
	}
	assertCollectionLength(t, storage, values, want)
}

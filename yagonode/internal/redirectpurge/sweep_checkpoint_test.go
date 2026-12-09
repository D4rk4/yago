package redirectpurge

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/boltvault"
	"github.com/D4rk4/yago/yagonode/internal/memvault"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type rawSweepCheckpointCodec struct{}

func (rawSweepCheckpointCodec) Encode(value []byte) ([]byte, error) { return value, nil }

func (rawSweepCheckpointCodec) Decode(value []byte) ([]byte, error) { return value, nil }

type refusingWriteEngine struct{}

func (refusingWriteEngine) Update(_ context.Context, operation func(vault.EngineTxn) error) error {
	return operation(refusingWriteTxn{})
}

func (refusingWriteEngine) View(_ context.Context, operation func(vault.EngineTxn) error) error {
	return operation(refusingWriteTxn{})
}

func (refusingWriteEngine) Provision(vault.Name) error { return nil }

func (refusingWriteEngine) UsedBytes(context.Context) (int64, error) { return 0, nil }

func (refusingWriteEngine) QuotaBytes() int64 { return 0 }

func (refusingWriteEngine) Close() error { return nil }

type refusingWriteTxn struct{}

func (refusingWriteTxn) Bucket(vault.Name) vault.EngineBucket { return refusingWriteBucket{} }

func (refusingWriteTxn) Writable() bool { return true }

type refusingWriteBucket struct{}

func (refusingWriteBucket) Get(vault.Key) []byte { return nil }

func (refusingWriteBucket) Put(vault.Key, []byte) error { return errors.New("write refused") }

func (refusingWriteBucket) Delete(vault.Key) error { return nil }

func (refusingWriteBucket) Scan(vault.Key, func(vault.Key, []byte) (bool, error)) error {
	return nil
}

func TestSweepCheckpointRepositoryPersistsAcrossReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "redirect-purge.db")
	storage, err := boltvault.Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	repository, err := OpenSweepCheckpoints(storage)
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := repository.Load(t.Context()); err != nil || found {
		t.Fatalf("empty repository load = %v, %v", found, err)
	}
	want := SweepCheckpoint{RuleVersion: PurgeRuleVersion, Continuation: "position"}
	if err := repository.Replace(t.Context(), want); err != nil {
		t.Fatal(err)
	}
	if err := storage.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := boltvault.Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	repository, err = OpenSweepCheckpoints(reopened)
	if err != nil {
		t.Fatal(err)
	}
	got, found, err := repository.Load(t.Context())
	if err != nil || !found || got != want {
		t.Fatalf("reopened checkpoint = %+v, %v, %v", got, found, err)
	}
}

func TestSweepCheckpointRepositoryIgnoresUnknownFields(t *testing.T) {
	storage := openSweepCheckpointVault(t, `{"rule_version":1,"complete":true,"later":"x"}`)
	repository, err := OpenSweepCheckpoints(storage)
	if err != nil {
		t.Fatal(err)
	}
	got, found, err := repository.Load(t.Context())
	if err != nil || !found || got != (SweepCheckpoint{RuleVersion: 1, Complete: true}) {
		t.Fatalf("forward checkpoint = %+v, %v, %v", got, found, err)
	}
}

func TestSweepCheckpointRepositoryReportsStorageFailures(t *testing.T) {
	storage, err := memvault.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	repository, err := OpenSweepCheckpoints(storage)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenSweepCheckpoints(storage); err == nil {
		t.Fatal("duplicate checkpoint repository opened")
	}
	if err := storage.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := repository.Load(t.Context()); err == nil {
		t.Fatal("closed checkpoint repository loaded")
	}
	if err := repository.Replace(t.Context(), SweepCheckpoint{}); err == nil {
		t.Fatal("closed checkpoint repository replaced")
	}

	corrupt, err := OpenSweepCheckpoints(openSweepCheckpointVault(t, "{"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := corrupt.Load(t.Context()); err == nil {
		t.Fatal("corrupt checkpoint loaded")
	}

	refusing, err := vault.New(refusingWriteEngine{})
	if err != nil {
		t.Fatal(err)
	}
	failing, err := OpenSweepCheckpoints(refusing)
	if err != nil {
		t.Fatal(err)
	}
	if err := failing.Replace(t.Context(), SweepCheckpoint{}); err == nil {
		t.Fatal("refused checkpoint write succeeded")
	}
}

func openSweepCheckpointVault(t *testing.T, stored string) *vault.Vault {
	t.Helper()
	path := filepath.Join(t.TempDir(), "redirect-purge.db")
	storage, err := boltvault.Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := vault.Register(storage, sweepCheckpointBucket, rawSweepCheckpointCodec{})
	if err != nil {
		t.Fatal(err)
	}
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		return raw.Put(tx, sweepCheckpointKey, []byte(stored))
	}); err != nil {
		t.Fatal(err)
	}
	if err := storage.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := boltvault.Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })

	return reopened
}

package shardvault

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	boltErrors "go.etcd.io/bbolt/errors"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type presenceWriter interface {
	PutWithPresence(vault.Key, []byte) (bool, error)
}

func TestShardPresenceWritePreservesValuesAndSkipsIdenticalWrites(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "vault")
	e := openPendingWritesEngine(t, dir)
	key := vault.Key("record")
	write := func(value string, wantExisting bool) {
		t.Helper()
		err := e.Update(context.Background(), func(txn vault.EngineTxn) error {
			writer, ok := txn.Bucket(testBucket).(presenceWriter)
			if !ok {
				return errors.New("presence write is unavailable")
			}
			existed, err := writer.PutWithPresence(key, []byte(value))
			if err != nil {
				return fmt.Errorf("presence write: %w", err)
			}
			if existed != wantExisting {
				return fmt.Errorf("presence = %v, want %v", existed, wantExisting)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("write %q: %v", value, err)
		}
	}

	write("first", false)
	before := shardWriteActivities(t, e)
	write("first", true)
	assertAdvancedShards(t, before, shardWriteActivities(t, e), nil)
	write("changed", true)
	assertAdvancedShards(t, before, shardWriteActivities(t, e), []int{e.route(testBucket, key)})
	if err := e.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	reopened := openPendingWritesEngine(t, dir)
	assertSameRecords(t, map[string]string{"record": "changed"}, readAllRecords(t, reopened))
}

func TestShardPresenceWriteRejectsEmptyKey(t *testing.T) {
	e := openPendingWritesEngine(t, filepath.Join(t.TempDir(), "vault"))
	err := e.Update(context.Background(), func(txn vault.EngineTxn) error {
		writer, ok := txn.Bucket(testBucket).(presenceWriter)
		if !ok {
			return errors.New("presence write is unavailable")
		}
		_, err := writer.PutWithPresence(nil, []byte("value"))
		if err != nil {
			return fmt.Errorf("presence write: %w", err)
		}
		return nil
	})
	if !errors.Is(err, boltErrors.ErrKeyRequired) {
		t.Fatalf("write error = %v, want %v", err, boltErrors.ErrKeyRequired)
	}
	assertSameRecords(t, map[string]string{}, readAllRecords(t, e))
}

func TestShardPresenceWriteReturnsShardAccessFailure(t *testing.T) {
	e := openTestEngine(t)
	err := e.Update(context.Background(), func(txn vault.EngineTxn) error {
		writer, ok := txn.Bucket("unprovisioned").(presenceWriter)
		if !ok {
			return errors.New("presence write is unavailable")
		}
		_, err := writer.PutWithPresence(vault.Key("record"), []byte("value"))
		if err != nil {
			return fmt.Errorf("presence write: %w", err)
		}
		return nil
	})
	if err == nil || err.Error() == "presence write is unavailable" {
		t.Fatalf("access error = %v, want an unprovisioned bucket error", err)
	}
}

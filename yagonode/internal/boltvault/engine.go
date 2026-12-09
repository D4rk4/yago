// Package boltvault is the bbolt implementation of the vault Engine. It owns the
// embedded database file and is the single holder of the database handle; no
// caller receives the raw handle and no bolt type appears on its exported
// surface.
package boltvault

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type engine struct {
	db         *bolt.DB
	quotaBytes int64
	writes     writerAdmission
}

func (*engine) AtomicUpdates() bool { return true }

var newVault = vault.New

func Open(path string, quotaBytes int64) (*vault.Vault, error) {
	return open(path, quotaBytes, nil)
}

func OpenWithLockTimeout(path string, timeout time.Duration) (*vault.Vault, error) {
	if timeout <= 0 {
		return nil, fmt.Errorf("open storage: timeout must be positive")
	}

	return open(path, 0, &bolt.Options{Timeout: timeout})
}

func open(
	path string,
	quotaBytes int64,
	options *bolt.Options,
) (*vault.Vault, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, fmt.Errorf("create storage directory: %w", err)
	}

	db, err := bolt.Open(path, 0o600, options)
	if err != nil {
		return nil, fmt.Errorf("open storage: %w", err)
	}

	storageEngine := &engine{db: db, quotaBytes: quotaBytes}
	vaulted, err := newVault(storageEngine)
	if err != nil {
		_ = db.Close()

		return nil, fmt.Errorf("initialize storage: %w", err)
	}

	return vaulted, nil
}

func (e *engine) Provision(name vault.Name) error {
	e.writes.acquireUnbounded()
	defer e.writes.release()

	if err := e.db.Update(func(tx *bolt.Tx) error {
		if _, createErr := tx.CreateBucketIfNotExists([]byte(name)); createErr != nil {
			return fmt.Errorf("create bucket: %w", createErr)
		}

		return nil
	}); err != nil {
		return fmt.Errorf("provision bucket %s: %w", name, err)
	}

	return nil
}

func (e *engine) Update(ctx context.Context, fn func(vault.EngineTxn) error) error {
	if err := e.writes.acquire(ctx); err != nil {
		return err
	}
	defer e.writes.release()

	if err := e.db.Update(func(tx *bolt.Tx) error {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("context: %w", err)
		}
		if err := fn(boltTxn{tx: tx, writable: true}); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("context: %w", err)
		}
		if !holdsPendingWrites(tx) {
			return errNoPendingWrites
		}

		return nil
	}); err != nil {
		if errors.Is(err, errNoPendingWrites) {
			return nil
		}
		if storageAtCapacityError(err) {
			return vault.ErrAtCapacity
		}

		return fmt.Errorf("update storage: %w", err)
	}

	return nil
}

func (e *engine) View(_ context.Context, fn func(vault.EngineTxn) error) error {
	if err := e.db.View(func(tx *bolt.Tx) error {
		return fn(boltTxn{tx: tx, writable: false})
	}); err != nil {
		return fmt.Errorf("read storage: %w", err)
	}

	return nil
}

func (e *engine) Close() error {
	return wrapCloseError(e.db.Close())
}

func wrapCloseError(err error) error {
	if err != nil {
		return fmt.Errorf("close storage: %w", err)
	}

	return nil
}

type boltTxn struct {
	tx       *bolt.Tx
	writable bool
}

func (t boltTxn) Writable() bool { return t.writable }

func (t boltTxn) Bucket(name vault.Name) vault.EngineBucket {
	return boltBucket{bucket: t.tx.Bucket([]byte(name))}
}

type boltBucket struct {
	bucket *bolt.Bucket
}

func (b boltBucket) Get(key vault.Key) []byte {
	return b.bucket.Get(key)
}

func (b boltBucket) Contains(key vault.Key) bool {
	return b.bucket.Get(key) != nil
}

func (b boltBucket) Put(key vault.Key, val []byte) error {
	if existing := b.bucket.Get(
		key,
	); b.bucket.Writable() && existing != nil &&
		bytes.Equal(existing, val) {
		return nil
	}
	if err := b.bucket.Put(key, val); err != nil {
		return fmt.Errorf("store: %w", err)
	}

	return nil
}

func (b boltBucket) Delete(key vault.Key) error {
	if err := b.bucket.Delete(key); err != nil {
		return fmt.Errorf("delete: %w", err)
	}

	return nil
}

func (b boltBucket) Scan(prefix vault.Key, fn func(vault.Key, []byte) (bool, error)) error {
	cursor := b.bucket.Cursor()

	var key, raw []byte
	if len(prefix) == 0 {
		key, raw = cursor.First()
	} else {
		key, raw = cursor.Seek(prefix)
	}

	for ; key != nil; key, raw = cursor.Next() {
		if len(prefix) > 0 && !bytes.HasPrefix(key, prefix) {
			break
		}

		keep, err := fn(key, raw)
		if err != nil {
			return err
		}
		if !keep {
			return nil
		}
	}

	return nil
}

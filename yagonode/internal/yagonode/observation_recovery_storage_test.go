package yagonode

import (
	"context"
	"errors"
	"fmt"

	"github.com/D4rk4/yago/yagonode/internal/shardvault"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type observationRecoveryEngine struct {
	storage          *vault.Vault
	keys             map[vault.Name]*vault.Keyspace[[]byte]
	rejectAfterWrite bool
	rejectLength     bool
	uncertainCommit  bool
	writes           int
}

func openObservationRecoveryStorage(
	directory string,
) (*vault.Vault, *observationRecoveryEngine, error) {
	storage, err := shardvault.Open(directory, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("open shard storage: %w", err)
	}
	engine := &observationRecoveryEngine{
		storage: storage,
		keys:    map[vault.Name]*vault.Keyspace[[]byte]{},
	}
	outer, err := vault.New(engine)
	if err != nil {
		_ = storage.Close()
		return nil, nil, fmt.Errorf("open test storage: %w", err)
	}
	return outer, engine, nil
}

func (e *observationRecoveryEngine) Provision(name vault.Name) error {
	keys, err := vault.RegisterKeyspace(e.storage, name, observationRecoveryCodec{})
	if err != nil {
		return fmt.Errorf("register test bucket: %w", err)
	}
	e.keys[name] = keys
	return nil
}

func (e *observationRecoveryEngine) Update(
	ctx context.Context,
	apply func(vault.EngineTxn) error,
) error {
	err := e.storage.Update(ctx, func(tx *vault.Txn) error {
		return apply(observationRecoveryTxn{txn: tx, engine: e, writable: true})
	})
	if err != nil {
		return fmt.Errorf("update test storage: %w", err)
	}
	if e.uncertainCommit {
		e.uncertainCommit = false
		return errors.New("synthetic uncertain commit")
	}
	return nil
}

func (e *observationRecoveryEngine) View(
	ctx context.Context,
	read func(vault.EngineTxn) error,
) error {
	if err := e.storage.View(ctx, func(tx *vault.Txn) error {
		return read(observationRecoveryTxn{txn: tx, engine: e})
	}); err != nil {
		return fmt.Errorf("view test storage: %w", err)
	}
	return nil
}

func (e *observationRecoveryEngine) QuotaBytes() int64 { return e.storage.QuotaBytes() }

func (e *observationRecoveryEngine) UsedBytes(ctx context.Context) (int64, error) {
	used, err := e.storage.UsedBytes(ctx)
	if err != nil {
		return 0, fmt.Errorf("measure test storage: %w", err)
	}
	return used, nil
}

func (e *observationRecoveryEngine) Close() error {
	if err := e.storage.Close(); err != nil {
		return fmt.Errorf("close test storage: %w", err)
	}
	return nil
}

type observationRecoveryTxn struct {
	txn      *vault.Txn
	engine   *observationRecoveryEngine
	writable bool
}

func (t observationRecoveryTxn) Writable() bool { return t.writable }

func (t observationRecoveryTxn) Bucket(name vault.Name) vault.EngineBucket {
	return observationRecoveryBucketWriter{txn: t.txn, engine: t.engine, name: name}
}

type observationRecoveryBucketWriter struct {
	txn    *vault.Txn
	engine *observationRecoveryEngine
	name   vault.Name
}

func (b observationRecoveryBucketWriter) Get(key vault.Key) []byte {
	raw, _ := b.txn.ReadBucketValue(b.name, key)
	return raw
}

func (b observationRecoveryBucketWriter) Put(key vault.Key, value []byte) error {
	if b.name == observationRecoveryBucket {
		b.engine.writes++
	}
	if b.name == "__lengths__" && b.engine.rejectLength {
		return errors.New("synthetic collection length failure")
	}
	if err := b.engine.keys[b.name].Put(b.txn, key, value); err != nil {
		return fmt.Errorf("write test bucket: %w", err)
	}
	if b.name == observationRecoveryBucket && b.engine.rejectAfterWrite {
		return errors.New("synthetic callback failure after write")
	}
	return nil
}

func (b observationRecoveryBucketWriter) Delete(key vault.Key) error {
	if _, err := b.engine.keys[b.name].Delete(b.txn, key); err != nil {
		return fmt.Errorf("delete test bucket: %w", err)
	}
	return nil
}

func (b observationRecoveryBucketWriter) Scan(
	prefix vault.Key,
	visit func(vault.Key, []byte) (bool, error),
) error {
	var after vault.Key
	for {
		page, err := b.txn.ReadBucketPage(b.name, after, 64)
		if err != nil {
			return fmt.Errorf("read test bucket: %w", err)
		}
		for _, entry := range page.Entries {
			if len(prefix) > 0 &&
				(len(entry.Key) < len(prefix) || string(entry.Key[:len(prefix)]) != string(prefix)) {
				continue
			}
			proceed, err := visit(entry.Key, entry.Value)
			if err != nil {
				return fmt.Errorf("visit test bucket: %w", err)
			}
			if !proceed {
				return nil
			}
		}
		if !page.More {
			return nil
		}
		after = page.Entries[len(page.Entries)-1].Key
	}
}

type observationRecoveryCodec struct{}

func (observationRecoveryCodec) Encode(value []byte) ([]byte, error) { return value, nil }

func (observationRecoveryCodec) Decode(value []byte) ([]byte, error) { return value, nil }

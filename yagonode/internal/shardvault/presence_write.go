package shardvault

import (
	"bytes"
	"fmt"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func (b *shardBucket) PutWithPresence(key vault.Key, value []byte) (bool, error) {
	bucket, err := b.boltBucketFor(key)
	if err != nil {
		b.txn.latchAccessError(err)
		return false, err
	}
	encoded := encodeValue(value)
	previous := bucket.Get(key)
	existed := previous != nil
	if bytes.Equal(previous, encoded) {
		return existed, nil
	}
	if err := bucket.Put(key, encoded); err != nil {
		return existed, fmt.Errorf("store: %w", err)
	}
	b.txn.engine.noteWordKey(b.name, key)

	return existed, nil
}

package shardvault

import (
	"context"
	"fmt"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func (e *engine) BucketProvisioned(ctx context.Context, name vault.Name) (bool, error) {
	if err := acquireGlobalRead(ctx, &e.lifecycle); err != nil {
		return false, err
	}
	defer e.lifecycle.RUnlock()
	txn := e.newShardTxn(ctx, false, false)
	defer txn.release()
	count, err := txn.pinShardSet()
	if err != nil {
		return false, err
	}
	presentShards := 0
	for shard := range count {
		read, err := txn.shard(shard)
		if err != nil {
			return false, err
		}
		if read.Bucket([]byte(name)) != nil {
			presentShards++
		}
	}
	if presentShards != 0 && presentShards != count {
		return false, fmt.Errorf(
			"inspect bucket %s: present on %d of %d shards",
			name,
			presentShards,
			count,
		)
	}

	return presentShards == count, nil
}

package shardvault

import "github.com/D4rk4/yago/yagonode/internal/vault"

func (b *shardBucket) ValueChecksum(key vault.Key) (uint64, bool, error) {
	bucket, err := b.boltBucketFor(key)
	if err != nil {
		return 0, false, err
	}
	stored := bucket.Get(key)
	if stored == nil {
		return 0, false, nil
	}

	return vault.StoredValueChecksum(stored), true, nil
}

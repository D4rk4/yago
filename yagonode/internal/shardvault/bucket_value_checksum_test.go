package shardvault

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func shardValueChecksum(
	t *testing.T,
	engine *engine,
	bucket vault.Name,
	key vault.Key,
) (uint64, bool, error) {
	t.Helper()
	var checksum uint64
	var found bool
	var checksumErr error
	if err := engine.View(t.Context(), func(tx vault.EngineTxn) error {
		checksum, found, checksumErr = tx.Bucket(bucket).(*shardBucket).ValueChecksum(key)

		return nil
	}); err != nil {
		t.Fatal(err)
	}

	return checksum, found, checksumErr
}

func TestShardValueChecksumFollowsStoredBytes(t *testing.T) {
	engine := openTestEngine(t)
	key := vault.Key("document")
	for _, value := range [][]byte{[]byte("raw"), bytes.Repeat([]byte("compressed-"), 32)} {
		t.Run(fmt.Sprintf("%d", len(value)), func(t *testing.T) {
			stored := encodeValue(value)
			putBoundedTestValue(t, engine, key, stored)
			first, found, err := shardValueChecksum(t, engine, testBucket, key)
			if err != nil || !found || first != vault.StoredValueChecksum(stored) {
				t.Fatalf("checksum = %d/%t/%v", first, found, err)
			}
			putBoundedTestValue(t, engine, key, encodeValue(append(value, '!')))
			second, found, err := shardValueChecksum(t, engine, testBucket, key)
			if err != nil || !found || second == first {
				t.Fatalf("rewritten checksum = %d/%t/%v, first = %d", second, found, err, first)
			}
		})
	}
	if checksum, found, err := shardValueChecksum(
		t,
		engine,
		testBucket,
		vault.Key("missing"),
	); err != nil ||
		found ||
		checksum != 0 {
		t.Fatalf("missing checksum = %d/%t/%v", checksum, found, err)
	}
	if _, found, err := shardValueChecksum(t, engine, "unprovisioned", key); err == nil || found {
		t.Fatalf("unprovisioned checksum = %t/%v", found, err)
	}
}

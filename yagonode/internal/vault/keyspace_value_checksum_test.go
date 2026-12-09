package vault

import (
	"errors"
	"testing"
)

type checksummedBucket struct {
	*scriptedBucket
	checksum uint64
	found    bool
	err      error
}

func (b *checksummedBucket) ValueChecksum(Key) (uint64, bool, error) {
	return b.checksum, b.found, b.err
}

func TestKeyspaceValueChecksumFollowsStoredBytes(t *testing.T) {
	bucket := &scriptedBucket{values: map[string][]byte{"key": []byte("first")}}
	keyspace := &Keyspace[string]{name: "data", codec: internalStringCodec{}}
	tx := &Txn{etx: presenceTxn{bucket: bucket}}
	first, found, err := keyspace.ValueChecksum(tx, Key("key"))
	if err != nil || !found || first != StoredValueChecksum([]byte("first")) {
		t.Fatalf("first checksum = %d/%t/%v", first, found, err)
	}
	bucket.values["key"] = []byte("other")
	second, found, err := keyspace.ValueChecksum(tx, Key("key"))
	if err != nil || !found || second == first {
		t.Fatalf("rewritten checksum = %d/%t/%v, first = %d", second, found, err, first)
	}
	if checksum, found, err := keyspace.ValueChecksum(tx, Key("missing")); err != nil ||
		found || checksum != 0 {
		t.Fatalf("missing checksum = %d/%t/%v", checksum, found, err)
	}
}

func TestStoredValueChecksumSeparatesLengths(t *testing.T) {
	if StoredValueChecksum([]byte{0}) == StoredValueChecksum([]byte{0, 0}) {
		t.Fatal("values of different length share one checksum")
	}
}

func TestKeyspaceValueChecksumUsesEngineChecksum(t *testing.T) {
	keyspace := &Keyspace[string]{name: "data", codec: internalStringCodec{}}
	bucket := &checksummedBucket{scriptedBucket: &scriptedBucket{}, checksum: 7, found: true}
	tx := &Txn{etx: presenceTxn{bucket: bucket}}
	if checksum, found, err := keyspace.ValueChecksum(tx, Key("key")); err != nil ||
		!found || checksum != 7 {
		t.Fatalf("engine checksum = %d/%t/%v", checksum, found, err)
	}
	bucket.err = errors.New("checksum failed")
	if _, _, err := keyspace.ValueChecksum(tx, Key("key")); !errors.Is(err, bucket.err) {
		t.Fatalf("engine checksum error = %v", err)
	}
}

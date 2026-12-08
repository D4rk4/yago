package vault

import (
	"fmt"
	"hash/crc32"
)

type engineBucketValueChecksum interface {
	ValueChecksum(Key) (uint64, bool, error)
}

var storedValueChecksumTable = crc32.MakeTable(crc32.Castagnoli)

func StoredValueChecksum(stored []byte) uint64 {
	length := uint64(len(stored)) & 0xffffffff
	integrity := uint64(crc32.Checksum(stored, storedValueChecksumTable))

	return length<<32 | integrity
}

func (k *Keyspace[V]) ValueChecksum(tx *Txn, key Key) (uint64, bool, error) {
	if source, ok := tx.etx.Bucket(k.name).(engineBucketValueChecksum); ok {
		checksum, found, err := source.ValueChecksum(key)
		if err != nil {
			return 0, found, fmt.Errorf("read %s value checksum: %w", k.name, err)
		}

		return checksum, found, nil
	}
	raw, found, err := readEncodedValue(tx, k.name, key)
	if err != nil || !found {
		return 0, found, err
	}

	return StoredValueChecksum(raw), true, nil
}

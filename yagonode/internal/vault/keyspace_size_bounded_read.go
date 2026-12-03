package vault

import "fmt"

func (k *Keyspace[V]) GetWithinSize(tx *Txn, key Key, maximumBytes int) (V, bool, error) {
	var zero V
	raw, found, err := readEncodedValueWithinSize(tx, k.name, key, maximumBytes)
	if err != nil {
		return zero, found, fmt.Errorf("read %s: %w", k.name, err)
	}
	if !found {
		return zero, false, nil
	}
	value, err := k.codec.Decode(raw)
	if err != nil {
		return zero, true, corruptValueDecodeError(k.name, err)
	}

	return value, true, nil
}

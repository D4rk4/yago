package vault

import "fmt"

type engineBucketBoundedValueReader interface {
	ReadValueWithinSize(Key, int) ([]byte, bool, error)
}

func readEncodedValueWithinSize(
	tx *Txn,
	name Name,
	key Key,
	maximumBytes int,
) ([]byte, bool, error) {
	bucket := tx.etx.Bucket(name)
	var raw []byte
	var found bool
	var err error
	if reader, ok := bucket.(engineBucketBoundedValueReader); ok {
		raw, found, err = reader.ReadValueWithinSize(key, maximumBytes)
	} else {
		raw, found, err = readDecodedValueWithinSize(tx, name, key, maximumBytes)
	}
	if err != nil {
		return nil, found, fmt.Errorf("read bounded encoded value: %w", err)
	}
	if !found {
		return nil, false, nil
	}
	if len(raw) > maximumBytes {
		return nil, true, fmt.Errorf("%w: %s value size %d", ErrCorruptValue, name, len(raw))
	}

	return raw, true, nil
}

func readDecodedValueWithinSize(
	tx *Txn,
	name Name,
	key Key,
	maximumBytes int,
) ([]byte, bool, error) {
	if _, ok := tx.etx.Bucket(name).(engineBucketValueSizer); ok {
		size, found, err := encodedValueSize(tx, name, key)
		if err != nil || !found {
			return nil, found, err
		}
		if size > maximumBytes {
			return nil, true, fmt.Errorf("%w: %s value size %d", ErrCorruptValue, name, size)
		}
		raw, present, err := readEncodedValue(tx, name, key)
		if err != nil {
			return nil, true, err
		}
		if !present {
			return nil, true, fmt.Errorf(
				"%w: %s value disappeared during read",
				ErrCorruptValue,
				name,
			)
		}

		return raw, true, nil
	}

	return readEncodedValue(tx, name, key)
}

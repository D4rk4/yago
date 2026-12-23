package vault

import "fmt"

type BorrowedValue[V any] struct {
	stored []byte
	name   Name
	codec  Codec[V]
}

func (value BorrowedValue[V]) Bytes() []byte {
	return value.stored
}

func (value BorrowedValue[V]) Decode() (V, error) {
	decoded, err := value.codec.Decode(value.stored)
	if err != nil {
		var zero V

		return zero, corruptValueDecodeError(value.name, err)
	}

	return decoded, nil
}

func (c *Collection[V]) ScanBorrowed(
	tx *Txn,
	prefix Key,
	visit func(BorrowedValue[V]) (bool, error),
) error {
	if err := tx.etx.Bucket(c.name).Scan(prefix, func(_ Key, raw []byte) (bool, error) {
		return visit(BorrowedValue[V]{stored: raw, name: c.name, codec: c.codec})
	}); err != nil {
		return fmt.Errorf("scan %s: %w", c.name, err)
	}

	return nil
}

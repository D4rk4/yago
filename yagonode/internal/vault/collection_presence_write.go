package vault

import "fmt"

type presenceWriter interface {
	PutWithPresence(Key, []byte) (bool, error)
}

func putWithPresence(bucket EngineBucket, key Key, value []byte) (bool, error) {
	if writer, ok := bucket.(presenceWriter); ok {
		existed, err := writer.PutWithPresence(key, value)
		if err != nil {
			return existed, fmt.Errorf("put: %w", err)
		}
		return existed, nil
	}

	var existed bool
	if presence, ok := bucket.(interface{ Contains(Key) bool }); ok {
		existed = presence.Contains(key)
	} else {
		existed = bucket.Get(key) != nil
	}
	if err := bucket.Put(key, value); err != nil {
		return existed, fmt.Errorf("put: %w", err)
	}

	return existed, nil
}

package vault

import (
	"errors"
	"testing"
)

type presenceWriteBucket struct {
	*scriptedBucket
	calls int
}

func (b *presenceWriteBucket) PutWithPresence(key Key, value []byte) (bool, error) {
	b.calls++
	_, existed := b.values[string(key)]
	return existed, b.Put(key, value)
}

type presenceWriteTxn struct {
	data    EngineBucket
	lengths EngineBucket
}

func (t presenceWriteTxn) Bucket(name Name) EngineBucket {
	if name == lengthBucket {
		return t.lengths
	}
	return t.data
}

func (presenceWriteTxn) Writable() bool { return true }

func TestCollectionPutUsesPresenceWriteAndPreservesLength(t *testing.T) {
	data := &presenceWriteBucket{scriptedBucket: &scriptedBucket{values: map[string][]byte{}}}
	lengths := &scriptedBucket{values: map[string][]byte{}}
	collection := &Collection[string]{name: "data", codec: internalStringCodec{}}
	txn := &Txn{etx: presenceWriteTxn{data: data, lengths: lengths}}

	for _, value := range []string{"first", "first", "changed"} {
		if err := collection.Put(txn, Key("key"), value); err != nil {
			t.Fatalf("put %q: %v", value, err)
		}
	}
	if data.calls != 3 {
		t.Fatalf("combined writes = %d, want 3", data.calls)
	}
	if got := string(data.Get(Key("key"))); got != "changed" {
		t.Fatalf("stored value = %q, want changed", got)
	}
	if length, err := collection.Len(txn); err != nil || length != 1 {
		t.Fatalf("length = %d, error = %v, want 1 and nil", length, err)
	}
}

func TestCollectionPutUsesDirectPresenceForEmptyValues(t *testing.T) {
	data := &directPresenceBucket{scriptedBucket: &scriptedBucket{values: map[string][]byte{}}}
	lengths := &scriptedBucket{values: map[string][]byte{}}
	collection := &Collection[string]{name: "data", codec: internalStringCodec{}}
	txn := &Txn{etx: presenceWriteTxn{data: data, lengths: lengths}}

	for _, value := range []string{"", "", "changed"} {
		if err := collection.Put(txn, Key("key"), value); err != nil {
			t.Fatalf("put %q: %v", value, err)
		}
	}
	if data.checks != 3 {
		t.Fatalf("presence checks = %d, want 3", data.checks)
	}
	if got := string(data.Get(Key("key"))); got != "changed" {
		t.Fatalf("stored value = %q, want changed", got)
	}
	if length, err := collection.Len(txn); err != nil || length != 1 {
		t.Fatalf("length = %d, error = %v, want 1 and nil", length, err)
	}
}

func TestCollectionPutReturnsPresenceWriteFailureWithoutChangingLength(t *testing.T) {
	failure := errors.New("write refused")
	data := &presenceWriteBucket{scriptedBucket: &scriptedBucket{
		values: map[string][]byte{}, putErr: failure,
	}}
	lengths := &scriptedBucket{values: map[string][]byte{}}
	collection := &Collection[string]{name: "data", codec: internalStringCodec{}}
	txn := &Txn{etx: presenceWriteTxn{data: data, lengths: lengths}}

	if err := collection.Put(txn, Key("key"), "value"); !errors.Is(err, failure) {
		t.Fatalf("put error = %v, want %v", err, failure)
	}
	if data.calls != 1 || len(data.values) != 0 || len(lengths.values) != 0 {
		t.Fatalf("calls = %d, values = %v, lengths = %v", data.calls, data.values, lengths.values)
	}
}

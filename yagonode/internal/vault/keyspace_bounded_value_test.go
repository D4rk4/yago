package vault

import (
	"errors"
	"testing"
)

type boundedValueProbe struct {
	*scriptedBucket
	raw     []byte
	found   bool
	failure error
	calls   int
	limit   int
}

func (b *boundedValueProbe) ReadValueWithinSize(_ Key, maximumBytes int) ([]byte, bool, error) {
	b.calls++
	b.limit = maximumBytes
	return b.raw, b.found, b.failure
}

type sizedReadFailureBucket struct {
	*sizedBucket
	failure error
}

func (b *sizedReadFailureBucket) ReadValue(Key) ([]byte, bool, error) {
	return nil, false, b.failure
}

type boundedCodecProbe struct {
	calls int
}

func (c *boundedCodecProbe) Encode(value string) ([]byte, error) { return []byte(value), nil }
func (c *boundedCodecProbe) Decode(raw []byte) (string, error) {
	c.calls++
	return string(raw), nil
}

func TestKeyspaceBoundedReadUsesEngineCapability(t *testing.T) {
	codec := &boundedCodecProbe{}
	bucket := &boundedValueProbe{
		scriptedBucket: &scriptedBucket{values: map[string][]byte{"key": []byte("fallback")}},
		raw:            []byte("value"),
		found:          true,
	}
	keyspace := &Keyspace[string]{name: "data", codec: codec}
	tx := &Txn{etx: presenceTxn{bucket: bucket}}
	value, found, err := keyspace.GetWithinSize(tx, Key("key"), 5)
	if err != nil || !found || value != "value" || bucket.calls != 1 || bucket.limit != 5 ||
		codec.calls != 1 {
		t.Fatalf(
			"bounded value = %q/%t/%v, calls %d/%d, limit %d",
			value,
			found,
			err,
			bucket.calls,
			codec.calls,
			bucket.limit,
		)
	}
	bucket.raw = nil
	bucket.found = true
	value, found, err = keyspace.GetWithinSize(tx, Key("empty"), 0)
	if err != nil || !found || value != "" || codec.calls != 2 {
		t.Fatalf("empty value = %q/%t/%v, codec calls %d", value, found, err, codec.calls)
	}
	bucket.found = false
	value, found, err = keyspace.GetWithinSize(tx, Key("missing"), 0)
	if err != nil || found || value != "" || codec.calls != 2 {
		t.Fatalf("missing value = %q/%t/%v, codec calls %d", value, found, err, codec.calls)
	}
}

func TestKeyspaceBoundedReadPreservesEngineFailures(t *testing.T) {
	failure := errors.New("bounded read failed")
	codec := &boundedCodecProbe{}
	bucket := &boundedValueProbe{scriptedBucket: &scriptedBucket{}, failure: failure, found: true}
	keyspace := &Keyspace[string]{name: "data", codec: codec}
	tx := &Txn{etx: presenceTxn{bucket: bucket}}
	for _, present := range []bool{false, true} {
		bucket.found = present
		_, found, err := keyspace.GetWithinSize(tx, Key("key"), 1)
		if found != present || !errors.Is(err, failure) || errors.Is(err, ErrCorruptValue) ||
			codec.calls != 0 {
			t.Fatalf("bounded read failure = %t/%v, codec calls %d", found, err, codec.calls)
		}
	}
}

func TestKeyspaceBoundedReadChecksDecodedFallback(t *testing.T) {
	codec := &boundedCodecProbe{}
	bucket := &successfulValueReader{
		scriptedBucket: &scriptedBucket{},
		raw:            []byte("value"),
		found:          true,
	}
	keyspace := &Keyspace[string]{name: "data", codec: codec}
	tx := &Txn{etx: presenceTxn{bucket: bucket}}
	value, found, err := keyspace.GetWithinSize(tx, Key("key"), 5)
	if err != nil || !found || value != "value" || codec.calls != 1 {
		t.Fatalf("fallback value = %q/%t/%v, codec calls %d", value, found, err, codec.calls)
	}
	_, found, err = keyspace.GetWithinSize(tx, Key("key"), 4)
	if !found || !errors.Is(err, ErrCorruptValue) || codec.calls != 1 {
		t.Fatalf("oversized fallback = %t/%v, codec calls %d", found, err, codec.calls)
	}
	bucket.raw = nil
	value, found, err = keyspace.GetWithinSize(tx, Key("empty"), 0)
	if err != nil || !found || value != "" || codec.calls != 2 {
		t.Fatalf("empty fallback = %q/%t/%v, codec calls %d", value, found, err, codec.calls)
	}
	bucket.found = false
	value, found, err = keyspace.GetWithinSize(tx, Key("missing"), 0)
	if err != nil || found || value != "" || codec.calls != 2 {
		t.Fatalf("missing fallback = %q/%t/%v, codec calls %d", value, found, err, codec.calls)
	}
}

func TestKeyspaceBoundedReadChecksNonpositiveLimits(t *testing.T) {
	codec := &boundedCodecProbe{}
	bucket := &scriptedBucket{values: map[string][]byte{"empty": {}, "value": []byte("x")}}
	keyspace := &Keyspace[string]{name: "data", codec: codec}
	tx := &Txn{etx: presenceTxn{bucket: bucket}}
	for _, key := range []Key{Key("empty"), Key("value")} {
		_, found, err := keyspace.GetWithinSize(tx, key, -1)
		if !found || !errors.Is(err, ErrCorruptValue) || codec.calls != 0 {
			t.Fatalf("negative limit for %q = %t/%v, codec calls %d", key, found, err, codec.calls)
		}
	}
	_, found, err := keyspace.GetWithinSize(tx, Key("missing"), -1)
	if err != nil || found || codec.calls != 0 {
		t.Fatalf("negative limit for missing value = %t/%v", found, err)
	}
	_, found, err = keyspace.GetWithinSize(tx, Key("value"), 0)
	if !found || !errors.Is(err, ErrCorruptValue) || codec.calls != 0 {
		t.Fatalf("zero limit for nonempty value = %t/%v", found, err)
	}
	value, found, err := keyspace.GetWithinSize(tx, Key("empty"), 0)
	if err != nil || !found || value != "" || codec.calls != 1 {
		t.Fatalf("zero limit for empty value = %q/%t/%v", value, found, err)
	}
}

func TestKeyspaceBoundedReadChecksActualSizedValue(t *testing.T) {
	codec := &boundedCodecProbe{}
	bucket := &sizedBucket{
		scriptedBucket: &scriptedBucket{values: map[string][]byte{"key": []byte("value")}},
		size:           1, found: true,
	}
	keyspace := &Keyspace[string]{name: "data", codec: codec}
	tx := &Txn{etx: presenceTxn{bucket: bucket}}
	_, found, err := keyspace.GetWithinSize(tx, Key("key"), 4)
	if !found || !errors.Is(err, ErrCorruptValue) || codec.calls != 0 {
		t.Fatalf("incorrect size = %t/%v, codec calls %d", found, err, codec.calls)
	}
	value, found, err := keyspace.GetWithinSize(tx, Key("key"), 5)
	if err != nil || !found || value != "value" || codec.calls != 1 {
		t.Fatalf("accepted size = %q/%t/%v, codec calls %d", value, found, err, codec.calls)
	}
}

func TestKeyspaceBoundedReadPreservesSizedFallbackFailures(t *testing.T) {
	failure := errors.New("read failed")
	bucket := &sizedReadFailureBucket{
		sizedBucket: &sizedBucket{
			scriptedBucket: &scriptedBucket{}, size: 2, found: true,
		},
		failure: failure,
	}
	codec := &boundedCodecProbe{}
	keyspace := &Keyspace[string]{name: "data", codec: codec}
	tx := &Txn{etx: presenceTxn{bucket: bucket}}
	_, found, err := keyspace.GetWithinSize(tx, Key("key"), 1)
	if !found || !errors.Is(err, ErrCorruptValue) || codec.calls != 0 {
		t.Fatalf("oversized precheck = %t/%v", found, err)
	}
	_, found, err = keyspace.GetWithinSize(tx, Key("key"), 2)
	if !found || !errors.Is(err, failure) || errors.Is(err, ErrCorruptValue) || codec.calls != 0 {
		t.Fatalf("sized fallback failure = %t/%v", found, err)
	}
}

func TestKeyspaceBoundedReadPreservesFallbackFailure(t *testing.T) {
	failure := errors.New("read failed")
	bucket := &failingValueReader{scriptedBucket: &scriptedBucket{}, failure: failure}
	keyspace := &Keyspace[string]{name: "data", codec: internalStringCodec{}}
	tx := &Txn{etx: presenceTxn{bucket: bucket}}
	for _, present := range []bool{false, true} {
		bucket.found = present
		_, found, err := keyspace.GetWithinSize(tx, Key("key"), 5)
		if found != present || !errors.Is(err, failure) || errors.Is(err, ErrCorruptValue) {
			t.Fatalf("fallback read failure = %t/%v", found, err)
		}
	}
}

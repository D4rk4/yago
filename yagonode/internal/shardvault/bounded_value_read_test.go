package shardvault

import (
	"bytes"
	"errors"
	"fmt"
	"runtime"
	"testing"

	"github.com/klauspost/compress/zstd"
	bolt "go.etcd.io/bbolt"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func boundedTestFrame(t *testing.T, value []byte, single bool) []byte {
	t.Helper()
	encoder, err := zstd.NewWriter(
		nil,
		zstd.WithEncoderConcurrency(1),
		zstd.WithSingleSegment(single),
		zstd.WithZeroFrames(true),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = encoder.Close() }()
	return encoder.EncodeAll(value, nil)
}

func putBoundedTestValue(t *testing.T, engine *engine, key vault.Key, value []byte) {
	t.Helper()
	shard := engine.route(testBucket, key)
	if err := engine.shards[shard].Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte(testBucket)).Put(key, value)
	}); err != nil {
		t.Fatal(err)
	}
}

func boundedTestKeyspace(t *testing.T, engine *engine) (*vault.Vault, *vault.Keyspace[string]) {
	t.Helper()
	storage, err := vault.New(engine)
	if err != nil {
		t.Fatal(err)
	}
	values, err := vault.RegisterKeyspace(storage, testBucket, stringCodec{})
	if err != nil {
		t.Fatal(err)
	}
	return storage, values
}

type boundedShardExpectation struct {
	key     vault.Key
	limit   int
	value   string
	present bool
	corrupt bool
}

func assertBoundedShardRead(
	t *testing.T,
	storage *vault.Vault,
	values *vault.Keyspace[string],
	expected boundedShardExpectation,
) {
	t.Helper()
	err := storage.View(t.Context(), func(tx *vault.Txn) error {
		value, found, readErr := values.GetWithinSize(tx, expected.key, expected.limit)
		if found != expected.present || value != expected.value ||
			errors.Is(readErr, vault.ErrCorruptValue) != expected.corrupt ||
			(!expected.corrupt && readErr != nil) {
			return fmt.Errorf("bounded read = %q/%t/%w", value, found, readErr)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestShardBoundedReadAcceptsStoredFormatsAndLimits(t *testing.T) {
	engine := openTestEngine(t)
	storage, values := boundedTestKeyspace(t, engine)
	short := bytes.Repeat([]byte("short-record-"), 10)
	encoded := encodeValue(short)
	if encoded[0] != tagZstd {
		t.Fatal("short value was not compressed")
	}
	var header zstd.Header
	if err := header.Decode(encoded[1:]); err != nil || header.HasFCS {
		t.Fatalf("default short frame header = %+v/%v", header, err)
	}
	putBoundedTestValue(t, engine, vault.Key("short"), encoded)
	putBoundedTestValue(t, engine, vault.Key("raw"), encodeValue([]byte("raw")))
	putBoundedTestValue(t, engine, vault.Key("empty"), encodeValue(nil))
	putBoundedTestValue(
		t,
		engine,
		vault.Key("empty-frame"),
		append([]byte{tagZstd}, boundedTestFrame(t, nil, true)...),
	)
	largeWindow := boundedTestFrame(t, short, false)
	largeWindow[5] = 0x60
	putBoundedTestValue(
		t,
		engine,
		vault.Key("default-window"),
		append([]byte{tagZstd}, largeWindow...),
	)
	for _, expected := range []boundedShardExpectation{
		{vault.Key("default-window"), len(short), string(short), true, false},
		{vault.Key("short"), len(short), string(short), true, false},
		{vault.Key("short"), len(short) - 1, "", true, true},
		{vault.Key("short"), int(^uint(0) >> 1), string(short), true, false},
		{vault.Key("raw"), 3, "raw", true, false},
		{vault.Key("raw"), 2, "", true, true},
		{vault.Key("empty"), 0, "", true, false},
		{vault.Key("empty-frame"), 0, "", true, false},
		{vault.Key("empty"), -1, "", true, true},
		{vault.Key("empty-frame"), -1, "", true, true},
		{vault.Key("missing"), -1, "", false, false},
	} {
		assertBoundedShardRead(t, storage, values, expected)
	}
}

func TestShardBoundedReadRefusesMissingFrame(t *testing.T) {
	engine := openTestEngine(t)
	storage, values := boundedTestKeyspace(t, engine)
	value := bytes.Repeat([]byte("short-record-"), 10)
	putBoundedTestValue(t, engine, vault.Key("valid"), encodeValue(value))
	putBoundedTestValue(t, engine, vault.Key("missing-frame"), []byte{tagZstd})
	putBoundedTestValue(t, engine, vault.Key("empty-raw"), encodeValue(nil))
	putBoundedTestValue(
		t,
		engine,
		vault.Key("empty-frame"),
		append([]byte{tagZstd}, boundedTestFrame(t, nil, true)...),
	)
	for _, test := range []struct {
		limit   int
		value   string
		corrupt bool
	}{
		{0, "", true},
		{len(value), string(value), false},
		{len(value) + 1, string(value), false},
	} {
		t.Run(fmt.Sprintf("limit-%d", test.limit), func(t *testing.T) {
			assertBoundedShardRead(t, storage, values, boundedShardExpectation{
				vault.Key("valid"), test.limit, test.value, true, test.corrupt,
			})
			assertBoundedShardRead(t, storage, values, boundedShardExpectation{
				vault.Key("empty-raw"), test.limit, "", true, false,
			})
			assertBoundedShardRead(t, storage, values, boundedShardExpectation{
				vault.Key("empty-frame"), test.limit, "", true, false,
			})
			assertBoundedShardRead(t, storage, values, boundedShardExpectation{
				vault.Key("missing-frame"), test.limit, "", true, true,
			})
		})
	}
}

func TestShardBoundedReadChecksAllFrames(t *testing.T) {
	engine := openTestEngine(t)
	storage, values := boundedTestKeyspace(t, engine)
	first := bytes.Repeat([]byte("a"), 129)
	second := bytes.Repeat([]byte("b"), 129)
	for _, single := range []bool{false, true} {
		name := fmt.Sprintf("single-%t", single)
		frame := boundedTestFrame(t, first, single)
		var header zstd.Header
		if err := header.Decode(frame); err != nil || header.HasFCS != single {
			t.Fatalf("frame header = %+v/%v", header, err)
		}
		stored := append([]byte{tagZstd}, frame...)
		stored = append(stored, boundedTestFrame(t, second, single)...)
		putBoundedTestValue(t, engine, vault.Key(name), stored)
		assertBoundedShardRead(t, storage, values, boundedShardExpectation{
			vault.Key(name), len(first) + len(second), string(first) + string(second), true, false,
		})
		assertBoundedShardRead(t, storage, values, boundedShardExpectation{
			vault.Key(name), len(first) + len(second) - 1, "", true, true,
		})
	}
}

func TestShardBoundedReadRefusesCorruptionAtExactLimit(t *testing.T) {
	engine := openTestEngine(t)
	storage, values := boundedTestKeyspace(t, engine)
	value := bytes.Repeat([]byte("content"), 20)
	frame := boundedTestFrame(t, value, false)
	checksum := append([]byte(nil), frame...)
	checksum[len(checksum)-1] ^= 1
	truncated := frame[:len(frame)-1]
	trailing := append(append([]byte(nil), frame...), 0x28)
	raw := encodeValue(value[:3])
	raw[len(raw)-1] ^= 1
	for name, stored := range map[string][]byte{
		"checksum":  append([]byte{tagZstd}, checksum...),
		"truncated": append([]byte{tagZstd}, truncated...),
		"trailing":  append([]byte{tagZstd}, trailing...),
		"raw":       raw,
		"tag":       {0xff},
		"empty":     {},
	} {
		putBoundedTestValue(t, engine, vault.Key(name), stored)
		assertBoundedShardRead(
			t,
			storage,
			values,
			boundedShardExpectation{vault.Key(name), len(value), "", true, true},
		)
	}
}

func TestShardBoundedReadLimitsConcatenatedAllocation(t *testing.T) {
	engine := openTestEngine(t)
	storage, values := boundedTestKeyspace(t, engine)
	const limit = 8 << 20
	first := boundedTestFrame(t, bytes.Repeat([]byte("a"), 129), true)
	second := boundedTestFrame(t, make([]byte, 32<<20), true)
	stored := append([]byte{tagZstd}, first...)
	stored = append(stored, second...)
	putBoundedTestValue(t, engine, vault.Key("large"), stored)
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	assertBoundedShardRead(
		t,
		storage,
		values,
		boundedShardExpectation{vault.Key("large"), limit, "", true, true},
	)
	runtime.ReadMemStats(&after)
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 4*limit {
		t.Fatalf("bounded read allocated %d bytes for limit %d", allocated, limit)
	}
}

func TestShardBoundedReadRejectsExcessiveWindow(t *testing.T) {
	engine := openTestEngine(t)
	storage, values := boundedTestKeyspace(t, engine)
	frame := boundedTestFrame(t, bytes.Repeat([]byte("a"), 129), false)
	frame[5] = 0xff
	putBoundedTestValue(t, engine, vault.Key("window"), append([]byte{tagZstd}, frame...))
	assertBoundedShardRead(
		t,
		storage,
		values,
		boundedShardExpectation{vault.Key("window"), 129, "", true, true},
	)
}

func TestShardBoundedReadCorruptionCanBeRepaired(t *testing.T) {
	engine := openTestEngine(t)
	key := vault.Key("corrupt")
	storeCorruptShardValue(t, engine, testBucket, key)
	err := engine.Update(t.Context(), func(tx vault.EngineTxn) error {
		bucket := tx.Bucket(testBucket).(*shardBucket)
		_, found, readErr := bucket.ReadValueWithinSize(key, 5)
		if !found || !errors.Is(readErr, vault.ErrCorruptValue) {
			return fmt.Errorf("read corrupt value: found %t: %w", found, readErr)
		}
		return bucket.Put(key, []byte("fixed"))
	})
	if err != nil {
		t.Fatal(err)
	}
	storage, values := boundedTestKeyspace(t, engine)
	assertBoundedShardRead(
		t,
		storage,
		values,
		boundedShardExpectation{key, 5, "fixed", true, false},
	)
}

func TestShardIgnoredBoundedReadFailureRollsBack(t *testing.T) {
	engine := openTestEngine(t)
	storage, values := boundedTestKeyspace(t, engine)
	failedKey, markerKey := keysOnDifferentShards(engine, testBucket)
	if err := engine.shards[engine.route(testBucket, failedKey)].Close(); err != nil {
		t.Fatal(err)
	}
	err := storage.View(t.Context(), func(tx *vault.Txn) error {
		_, found, readErr := values.GetWithinSize(tx, failedKey, 5)
		if found || readErr == nil || errors.Is(readErr, vault.ErrCorruptValue) {
			return fmt.Errorf("operational failure = %t/%w", found, readErr)
		}
		return nil
	})
	assertClosedShardOperationalError(t, err)
	err = storage.Update(t.Context(), func(tx *vault.Txn) error {
		_, _, _ = values.GetWithinSize(tx, failedKey, 5)
		return values.Put(tx, markerKey, "must roll back")
	})
	assertClosedShardOperationalError(t, err)
	assertShardValueMissing(t, engine, testBucket, markerKey)
}

func BenchmarkShardBoundedShortValue(b *testing.B) {
	value := bytes.Repeat([]byte("short-record-"), 10)
	stored := encodeValue(value)
	b.ReportAllocs()
	for b.Loop() {
		decoded, err := decodeValueWithinSize(stored, 8<<20)
		if err != nil || !bytes.Equal(decoded, value) {
			b.Fatalf("bounded decode = %d/%v", len(decoded), err)
		}
	}
}

package corpussignals

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/boltvault"
	"github.com/D4rk4/yago/yagonode/internal/hostrank"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

var errGraphCleanupTest = errors.New("graph cleanup test failure")

type graphCleanupWarning struct{ count int }

func (*graphCleanupWarning) Enabled(context.Context, slog.Level) bool { return true }
func (w *graphCleanupWarning) Handle(_ context.Context, record slog.Record) error {
	if record.Message == graphCleanupFailedMessage {
		w.count++
	}
	return nil
}
func (w *graphCleanupWarning) WithAttrs([]slog.Attr) slog.Handler { return w }
func (w *graphCleanupWarning) WithGroup(string) slog.Handler      { return w }

type graphCleanupFailureEngine struct {
	storage *vault.Vault
	spaces  map[vault.Name]*vault.Keyspace[[]byte]
	fail    bool
}

func (e *graphCleanupFailureEngine) Provision(name vault.Name) error {
	space, err := vault.RegisterKeyspace(e.storage, name, graphBytesCodec{})
	if err != nil {
		return fmt.Errorf("register test bucket: %w", err)
	}
	e.spaces[name] = space
	return nil
}

func (e *graphCleanupFailureEngine) Update(
	ctx context.Context,
	operation func(vault.EngineTxn) error,
) error {
	if err := e.storage.Update(ctx, func(tx *vault.Txn) error {
		return operation(graphCleanupFailureTxn{tx: tx, engine: e, writable: true})
	}); err != nil {
		return fmt.Errorf("update test vault: %w", err)
	}
	return nil
}

func (e *graphCleanupFailureEngine) View(
	ctx context.Context,
	operation func(vault.EngineTxn) error,
) error {
	if err := e.storage.View(ctx, func(tx *vault.Txn) error {
		return operation(graphCleanupFailureTxn{tx: tx, engine: e})
	}); err != nil {
		return fmt.Errorf("read test vault: %w", err)
	}
	return nil
}

func (e *graphCleanupFailureEngine) UsedBytes(ctx context.Context) (int64, error) {
	used, err := e.storage.UsedBytes(ctx)
	if err != nil {
		return 0, fmt.Errorf("measure test vault: %w", err)
	}
	return used, nil
}
func (*graphCleanupFailureEngine) QuotaBytes() int64 { return 0 }
func (*graphCleanupFailureEngine) Close() error      { return nil }

type graphCleanupFailureTxn struct {
	tx       *vault.Txn
	engine   *graphCleanupFailureEngine
	writable bool
}

func (t graphCleanupFailureTxn) Writable() bool { return t.writable }
func (t graphCleanupFailureTxn) Bucket(name vault.Name) vault.EngineBucket {
	return graphCleanupFailureBucket{tx: t.tx, engine: t.engine, name: name}
}

type graphCleanupFailureBucket struct {
	tx     *vault.Txn
	engine *graphCleanupFailureEngine
	name   vault.Name
}

func (b graphCleanupFailureBucket) Get(key vault.Key) []byte {
	value, found, err := b.engine.spaces[b.name].Get(b.tx, key)
	if err != nil {
		panic(err)
	}
	if !found {
		return nil
	}
	return value
}

func (b graphCleanupFailureBucket) Put(key vault.Key, value []byte) error {
	if err := b.engine.spaces[b.name].Put(b.tx, key, value); err != nil {
		return fmt.Errorf("write test bucket: %w", err)
	}
	return nil
}

func (b graphCleanupFailureBucket) Delete(key vault.Key) error {
	if b.engine.fail && b.name == graphDomainBucket {
		return errGraphCleanupTest
	}
	if _, err := b.engine.spaces[b.name].Delete(b.tx, key); err != nil {
		return fmt.Errorf("delete test bucket key: %w", err)
	}
	return nil
}

func (b graphCleanupFailureBucket) ReadKeyPageAfter(
	after vault.Key,
	limit int,
) (vault.BucketKeyPage, error) {
	page, err := b.tx.ReadBucketKeyPage(b.name, after, limit)
	if err != nil {
		return vault.BucketKeyPage{}, fmt.Errorf("read test bucket keys: %w", err)
	}
	return page, nil
}

func (b graphCleanupFailureBucket) Scan(vault.Key, func(vault.Key, []byte) (bool, error)) error {
	return errors.New("unexpected graph scan")
}

func TestDomainGraphCleanupFailureKeepsCommittedCheckpoint(t *testing.T) {
	warning := &graphCleanupWarning{}
	previous := slog.Default()
	slog.SetDefault(slog.New(warning))
	t.Cleanup(func() { slog.SetDefault(previous) })
	underlying, err := boltvault.Open(filepath.Join(t.TempDir(), "graph.db"), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = underlying.Close() })
	engine := &graphCleanupFailureEngine{
		storage: underlying,
		spaces:  map[vault.Name]*vault.Keyspace[[]byte]{},
	}
	storage, err := vault.New(engine)
	if err != nil {
		t.Fatal(err)
	}
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	if err := repository.Replace(t.Context(), graphCheckpoint(4, "example")); err != nil {
		t.Fatal(err)
	}
	replacement := graphCheckpoint(3, "test")
	engine.fail = true
	if err := repository.Replace(t.Context(), replacement); err != nil {
		t.Fatalf("committed checkpoint reported failure: %v", err)
	}
	loaded, found, err := repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(loaded.Graph, replacement.Graph) {
		t.Fatalf("committed checkpoint = %#v, %t, %v", loaded.Graph, found, err)
	}
	if len(graphBucketKeys(t, storage, graphDomainBucket)) != 2 || warning.count != 1 {
		t.Fatalf("cleanup failure left wrong chunks or warnings: %d", warning.count)
	}
	engine.fail = false
	if err := repository.Replace(t.Context(), replacement); err != nil {
		t.Fatal(err)
	}
	if len(graphBucketKeys(t, storage, graphDomainBucket)) != 1 || warning.count != 1 {
		t.Fatal("later publication did not remove the obsolete slot")
	}
}

func TestDomainGraphDomainChunkValidation(t *testing.T) {
	names := binary.BigEndian.AppendUint16(nil, uint16(len("one.test")))
	names = append(names, "one.test"...)
	values := make([]byte, 16)
	cases := []struct {
		name   string
		names  []byte
		values []byte
		count  int
		valid  bool
	}{
		{"valid", names, values, 1, true},
		{"short name", []byte{0}, values, 1, false},
		{"short authority", names, values[:15], 1, false},
		{"empty name", []byte{0, 0}, values, 1, false},
		{"oversized name", []byte{0, 4, 'a'}, values, 1, false},
		{"duplicate", append(append([]byte{}, names...), names...), make([]byte, 32), 2, false},
		{"extra names", append(append([]byte{}, names...), 0), values, 1, false},
		{"extra authority", names, append(append([]byte{}, values...), 0), 1, false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			graph := hostrank.DomainGraph{}
			authority := hostrank.AuthorityTable{}
			err := decodeGraphDomainChunk(
				&graph,
				authority,
				testCase.names,
				testCase.values,
				testCase.count,
			)
			if (err == nil) != testCase.valid {
				t.Fatalf("chunk validity = %v, error = %v", testCase.valid, err)
			}
			if testCase.valid && (len(graph.Domains) != 1 || graph.Domains[0] != "one.test") {
				t.Fatalf("decoded graph = %#v", graph)
			}
		})
	}
}

type damagedGraphChunk struct {
	name   string
	bucket vault.Name
	value  []byte
	remove bool
}

func TestDomainGraphCheckpointRejectsDamagedChunks(t *testing.T) {
	cases := []damagedGraphChunk{
		{"missing names", graphDomainBucket, nil, true},
		{"truncated names", graphDomainBucket, []byte{0}, false},
		{"missing authority", graphAuthorityBucket, nil, true},
		{"truncated authority", graphAuthorityBucket, []byte{0}, false},
		{"missing edges", graphEdgeBucket, nil, true},
		{"truncated edges", graphEdgeBucket, []byte{0}, false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) { checkDamagedGraphChunk(t, testCase) })
	}
}

func checkDamagedGraphChunk(t *testing.T, testCase damagedGraphChunk) {
	t.Helper()
	storage, err := boltvault.Open(filepath.Join(t.TempDir(), "graph.db"), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	original := graphCheckpoint(3, "example")
	if err := repository.Replace(t.Context(), original); err != nil {
		t.Fatal(err)
	}
	loaded, found, err := repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(loaded.Graph, original.Graph) {
		t.Fatalf("intact checkpoint = %#v, %t, %v", loaded.Graph, found, err)
	}
	damageGraphChunk(t, storage, repository, loaded, testCase)
	if _, found, err := repository.Load(t.Context()); err == nil || found {
		t.Fatalf("damaged checkpoint accepted: found=%t error=%v", found, err)
	}
	if err := repository.Replace(t.Context(), original); err != nil {
		t.Fatalf("rebuild damaged checkpoint: %v", err)
	}
	rebuilt, found, err := repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(rebuilt.Graph, original.Graph) {
		t.Fatalf("rebuilt checkpoint = %#v, %t, %v", rebuilt.Graph, found, err)
	}
}

func damageGraphChunk(
	t *testing.T,
	storage *vault.Vault,
	repository *CheckpointRepository,
	loaded Checkpoint,
	testCase damagedGraphChunk,
) {
	t.Helper()
	space, slot := repository.domains, loaded.GraphSlot
	switch testCase.bucket {
	case graphAuthorityBucket:
		space, slot = repository.authority, loaded.AuthoritySlot
	case graphEdgeBucket:
		space = repository.edges
	}
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		key := graphSlotKey(slot, 0)
		if testCase.remove {
			if _, err := space.Delete(tx, key); err != nil {
				return fmt.Errorf("delete graph chunk: %w", err)
			}
			return nil
		}
		if err := space.Put(tx, key, testCase.value); err != nil {
			return fmt.Errorf("damage graph chunk: %w", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

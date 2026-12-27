package corpussignals

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"reflect"
	"strings"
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
	storage       *vault.Vault
	spaces        map[vault.Name]*vault.Keyspace[[]byte]
	fail          bool
	failProvision vault.Name
	failRead      vault.Name
	failWrite     vault.Name
	failKeys      vault.Name
	failDelete    vault.Name
}

func (e *graphCleanupFailureEngine) Provision(name vault.Name) error {
	if name == e.failProvision {
		return errGraphCleanupTest
	}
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

func (b graphCleanupFailureBucket) ReadValue(key vault.Key) ([]byte, bool, error) {
	if b.name == b.engine.failRead {
		return nil, false, errGraphCleanupTest
	}
	value, found, err := b.engine.spaces[b.name].Get(b.tx, key)
	if err != nil {
		return nil, false, fmt.Errorf("read test bucket: %w", err)
	}
	return value, found, nil
}

func (b graphCleanupFailureBucket) Put(key vault.Key, value []byte) error {
	if b.name == b.engine.failWrite {
		return errGraphCleanupTest
	}
	if err := b.engine.spaces[b.name].Put(b.tx, key, value); err != nil {
		return fmt.Errorf("write test bucket: %w", err)
	}
	return nil
}

func (b graphCleanupFailureBucket) Delete(key vault.Key) error {
	if b.engine.fail && b.name == graphDomainBucket || b.name == b.engine.failDelete {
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
	if b.name == b.engine.failKeys {
		return vault.BucketKeyPage{}, errGraphCleanupTest
	}
	page, err := b.tx.ReadBucketKeyPage(b.name, after, limit)
	if err != nil {
		return vault.BucketKeyPage{}, fmt.Errorf("read test bucket keys: %w", err)
	}
	return page, nil
}

func (b graphCleanupFailureBucket) Scan(vault.Key, func(vault.Key, []byte) (bool, error)) error {
	return errors.New("unexpected graph scan")
}

func graphFailureStorage(t *testing.T) (*vault.Vault, *graphCleanupFailureEngine) {
	t.Helper()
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
	return storage, engine
}

func TestGraphRepositoryRefusesRegistrationFailures(t *testing.T) {
	for _, name := range []vault.Name{graphRunBucket, graphEdgeBucket, graphDomainBucket, graphAuthorityBucket} {
		t.Run(string(name), func(t *testing.T) {
			storage, engine := graphFailureStorage(t)
			engine.failProvision = name
			if _, err := Open(storage); !errors.Is(err, errGraphCleanupTest) {
				t.Fatalf("registration error = %v", err)
			}
		})
	}
	storage, _ := graphFailureStorage(t)
	if _, err := Open(storage); err != nil {
		t.Fatalf("valid repository was refused: %v", err)
	}
}

func TestGraphCheckpointWriteFailuresKeepPublishedSnapshot(t *testing.T) {
	for _, name := range []vault.Name{checkpointBucket, graphDomainBucket, graphAuthorityBucket, graphEdgeBucket} {
		t.Run(string(name), func(t *testing.T) { testGraphCheckpointWriteFailure(t, name) })
	}
}

func testGraphCheckpointWriteFailure(t *testing.T, name vault.Name) {
	t.Helper()
	storage, engine := graphFailureStorage(t)
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	original := graphCheckpoint(3, "example")
	if err := repository.Replace(t.Context(), original); err != nil {
		t.Fatal(err)
	}
	replacement := graphCheckpoint(4, "test")
	engine.failWrite = name
	if err := repository.Replace(t.Context(), replacement); !errors.Is(err, errGraphCleanupTest) {
		t.Fatalf("graph write error = %v", err)
	}
	engine.failWrite = ""
	loaded, found, err := repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(loaded.Graph, original.Graph) ||
		!reflect.DeepEqual(loaded.Authority, original.Authority) {
		t.Fatalf("checkpoint after failed write = %#v, %t, %v", loaded.Graph, found, err)
	}
	if err := repository.Replace(t.Context(), replacement); err != nil {
		t.Fatalf("retry graph write: %v", err)
	}
	loaded, found, err = repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(loaded.Graph, replacement.Graph) {
		t.Fatalf("checkpoint after retry = %#v, %t, %v", loaded.Graph, found, err)
	}
}

func TestGraphCheckpointReadFailuresPreserveSnapshot(t *testing.T) {
	storage, engine := graphFailureStorage(t)
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	original := graphCheckpoint(3, "example")
	if err := repository.Replace(t.Context(), original); err != nil {
		t.Fatal(err)
	}
	for _, name := range []vault.Name{checkpointBucket, graphDomainBucket, graphAuthorityBucket, graphEdgeBucket} {
		t.Run(string(name), func(t *testing.T) {
			engine.failRead = name
			if _, found, err := repository.Load(
				t.Context(),
			); !errors.Is(err, errGraphCleanupTest) ||
				found {
				t.Fatalf("graph load = %t, %v", found, err)
			}
			if name == checkpointBucket {
				if err := repository.Replace(
					t.Context(),
					graphCheckpoint(4, "test"),
				); !errors.Is(
					err,
					errGraphCleanupTest,
				) {
					t.Fatalf("graph replacement read error = %v", err)
				}
			}
			engine.failRead = ""
			loaded, found, err := repository.Load(t.Context())
			if err != nil || !found || !reflect.DeepEqual(loaded.Graph, original.Graph) ||
				!reflect.DeepEqual(loaded.Authority, original.Authority) {
				t.Fatalf("checkpoint after read failure = %#v, %t, %v", loaded.Graph, found, err)
			}
		})
	}
}

func TestGraphTrustWriteFailuresKeepPublishedSnapshot(t *testing.T) {
	for _, name := range []vault.Name{graphAuthorityBucket, checkpointBucket} {
		t.Run(string(name), func(t *testing.T) { testGraphTrustWriteFailure(t, name) })
	}
}

func testGraphTrustWriteFailure(t *testing.T, name vault.Name) {
	t.Helper()
	storage, engine := graphFailureStorage(t)
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	original := graphCheckpoint(graphChunkEntries+1, "example")
	if err := repository.Replace(t.Context(), original); err != nil {
		t.Fatal(err)
	}
	checkpoint, found, err := repository.Load(t.Context())
	if err != nil || !found {
		t.Fatalf("load = %t, %v", found, err)
	}
	checkpoint.TrustBlend = 0.75
	engine.failWrite = name
	if err := repository.ReplaceAuthority(
		t.Context(),
		checkpoint,
	); !errors.Is(
		err,
		errGraphCleanupTest,
	) {
		t.Fatalf("trust write error = %v", err)
	}
	engine.failWrite = ""
	loaded, found, err := repository.Load(t.Context())
	if err != nil || !found || loaded.TrustBlend == checkpoint.TrustBlend ||
		!reflect.DeepEqual(loaded.Graph, original.Graph) {
		t.Fatalf("checkpoint after failed trust write = %#v, %t, %v", loaded.Graph, found, err)
	}
	if err := repository.ReplaceAuthority(t.Context(), checkpoint); err != nil {
		t.Fatalf("retry trust write: %v", err)
	}
	loaded, found, err = repository.Load(t.Context())
	if err != nil || !found || loaded.TrustBlend != checkpoint.TrustBlend {
		t.Fatalf("checkpoint after trust retry = %t, %v", found, err)
	}
}

func TestGraphTrustRejectsInvalidGraphAndReadFailure(t *testing.T) {
	storage, engine := graphFailureStorage(t)
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	if err := repository.Replace(t.Context(), graphCheckpoint(3, "example")); err != nil {
		t.Fatal(err)
	}
	checkpoint, found, err := repository.Load(t.Context())
	if err != nil || !found {
		t.Fatalf("load = %t, %v", found, err)
	}
	invalid := checkpoint
	invalid.Graph.Edges = append([]hostrank.DomainEdge(nil), checkpoint.Graph.Edges...)
	invalid.Graph.Edges[0].Target = invalid.Graph.Edges[0].Source
	if err := repository.ReplaceAuthority(t.Context(), invalid); err == nil {
		t.Fatal("trust update accepted an invalid graph")
	}
	engine.failRead = checkpointBucket
	if err := repository.ReplaceAuthority(
		t.Context(),
		checkpoint,
	); !errors.Is(
		err,
		errGraphCleanupTest,
	) {
		t.Fatalf("trust checkpoint read error = %v", err)
	}
	engine.failRead = ""
	if err := repository.ReplaceAuthority(t.Context(), checkpoint); err != nil {
		t.Fatalf("valid trust update failed: %v", err)
	}
}

func TestGraphRunStorageFailuresPreserveVotes(t *testing.T) {
	storage, engine := graphFailureStorage(t)
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	engine.failKeys = graphRunBucket
	if _, err := repository.BeginDomainGraph(t.Context()); !errors.Is(err, errGraphCleanupTest) {
		t.Fatalf("run listing error = %v", err)
	}
	engine.failKeys = ""
	builder, err := repository.BeginDomainGraph(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	citation := []hostrank.Citation{{TargetURL: "https://target.test/", Confidence: 1}}
	if err := builder.AddPage(t.Context(), "https://source.example/", citation); err != nil {
		t.Fatal(err)
	}
	engine.failWrite = graphRunBucket
	if err := builder.flush(t.Context()); !errors.Is(err, errGraphCleanupTest) {
		t.Fatalf("run write error = %v", err)
	}
	engine.failWrite = ""
	if err := builder.flush(t.Context()); err != nil {
		t.Fatalf("retry run write: %v", err)
	}
	engine.failRead = graphRunBucket
	if _, err := builder.Finish(t.Context()); !errors.Is(err, errGraphCleanupTest) {
		t.Fatalf("run read error = %v", err)
	}
	engine.failRead = ""
	engine.failDelete = graphRunBucket
	if _, err := builder.Finish(t.Context()); !errors.Is(err, errGraphCleanupTest) {
		t.Fatalf("run cleanup error = %v", err)
	}
	engine.failDelete = ""
	graph, err := builder.Finish(t.Context())
	if err != nil || len(graph.Edges) != 1 || graph.Edges[0].FullPages != 1 {
		t.Fatalf("graph after retry = %#v, %v", graph, err)
	}
}

func TestGraphCheckpointWritesEmptyAndFullChunks(t *testing.T) {
	storage, _ := graphFailureStorage(t)
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	empty := validCheckpoint()
	empty.Graph = hostrank.DomainGraph{Domains: []string{}, Edges: []hostrank.DomainEdge{}}
	empty.Authority = hostrank.EmptyAuthorityTable()
	if err := repository.Replace(t.Context(), empty); err != nil {
		t.Fatalf("write empty graph: %v", err)
	}
	loaded, found, err := repository.Load(t.Context())
	if err != nil || !found || len(loaded.Graph.Domains) != 0 || loaded.Authority.Len() != 0 {
		t.Fatalf("empty graph = %#v, %t, %v", loaded.Graph, found, err)
	}
	full := graphCheckpoint(graphChunkEntries, "example")
	if err := repository.Replace(t.Context(), full); err != nil {
		t.Fatalf("write full chunk: %v", err)
	}
	loaded, found, err = repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(loaded.Graph, full.Graph) {
		t.Fatalf("full graph = %#v, %t, %v", loaded.Graph, found, err)
	}
	if err := repository.ReplaceAuthority(t.Context(), loaded); err != nil {
		t.Fatalf("write full authority chunk: %v", err)
	}
	updated, found, err := repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(updated.Authority, loaded.Authority) {
		t.Fatalf("full authority = %#v, %t, %v", updated.Authority, found, err)
	}
}

func TestGraphCleanupRetriesListingAndPages(t *testing.T) {
	storage, engine := graphFailureStorage(t)
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		for index := range 300 {
			if err := repository.domains.Put(tx, graphSlotKey(2, index), []byte{1}); err != nil {
				return fmt.Errorf("write obsolete chunk: %w", err)
			}
		}
		return repository.domains.Put(tx, graphSlotKey(1, 0), []byte{2})
	}); err != nil {
		t.Fatal(err)
	}
	collection := graphChunkCollection{graphDomainBucket, repository.domains, 1, 1}
	engine.failKeys = graphDomainBucket
	if err := repository.cleanGraphCollection(
		t.Context(),
		collection,
	); !errors.Is(
		err,
		errGraphCleanupTest,
	) {
		t.Fatalf("cleanup listing error = %v", err)
	}
	engine.failKeys = ""
	if keys := graphBucketKeys(t, storage, graphDomainBucket); len(keys) != 301 {
		t.Fatalf("failed listing changed chunks: %d", len(keys))
	}
	if err := repository.cleanGraphCollection(t.Context(), collection); err != nil {
		t.Fatalf("retry cleanup: %v", err)
	}
	if keys := graphBucketKeys(
		t,
		storage,
		graphDomainBucket,
	); len(keys) != 1 ||
		!reflect.DeepEqual(keys[0], graphSlotKey(1, 0)) {
		t.Fatalf("retained chunks = %v", keys)
	}
}

func TestGraphAddPagePropagatesWriteFailureAndCancellation(t *testing.T) {
	storage, engine := graphFailureStorage(t)
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	builder, err := repository.BeginDomainGraph(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	citation := []hostrank.Citation{{TargetURL: "https://target.test/", Confidence: 1}}
	for range graphRunEntries - 1 {
		if err := builder.AddPage(t.Context(), "https://source.example/", citation); err != nil {
			t.Fatal(err)
		}
	}
	engine.failWrite = graphRunBucket
	if err := builder.AddPage(
		t.Context(),
		"https://source.example/",
		citation,
	); !errors.Is(
		err,
		errGraphCleanupTest,
	) {
		t.Fatalf("page write error = %v", err)
	}
	engine.failWrite = ""
	if err := builder.flush(t.Context()); err != nil {
		t.Fatalf("retry page write: %v", err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := builder.AddPage(
		canceled,
		"https://source.example/",
		nil,
	); !errors.Is(
		err,
		context.Canceled,
	) {
		t.Fatalf("canceled page error = %v", err)
	}
	graph, err := builder.Finish(t.Context())
	if err != nil || len(graph.Edges) != 1 ||
		graph.Edges[0].FullPages != hostrank.MaximumSourcePagesPerDomain {
		t.Fatalf("graph after retry = %#v, %v", graph, err)
	}
}

func TestGraphValidationRejectsOversizedCollections(t *testing.T) {
	for _, graph := range []hostrank.DomainGraph{
		{Domains: make([]string, maximumGraphDomains+1)},
		{Edges: make([]hostrank.DomainEdge, maximumGraphEdges+1)},
	} {
		if err := validateDomainGraph(graph, hostrank.EmptyAuthorityTable()); err == nil {
			t.Fatal("oversized graph was accepted")
		}
	}
	graph := hostrank.DomainGraph{Domains: []string{}, Edges: []hostrank.DomainEdge{}}
	if err := validateDomainGraph(graph, hostrank.EmptyAuthorityTable()); err != nil {
		t.Fatalf("empty graph was refused: %v", err)
	}
}

func TestGraphLoadRefusesInvalidMetadataAndEvidence(t *testing.T) {
	storage, _ := graphFailureStorage(t)
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	original := graphCheckpoint(3, "example")
	if err := repository.Replace(t.Context(), original); err != nil {
		t.Fatal(err)
	}
	loaded, found, err := repository.Load(t.Context())
	if err != nil || !found {
		t.Fatalf("initial checkpoint = %t, %v", found, err)
	}
	invalidHeader := loaded
	invalidHeader.GraphDomains = maximumGraphDomains + 1
	if err := repository.loadDomainGraph(t.Context(), &invalidHeader); err == nil {
		t.Fatal("oversized graph header was accepted")
	}
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		return repository.edges.Put(
			tx,
			graphSlotKey(loaded.GraphSlot, 0),
			make([]byte, len(loaded.Graph.Edges)*10),
		)
	}); err != nil {
		t.Fatal(err)
	}
	if _, found, err := repository.Load(t.Context()); err == nil || found {
		t.Fatalf("invalid graph edges were accepted: %t, %v", found, err)
	}
	if err := repository.Replace(t.Context(), original); err != nil {
		t.Fatalf("rebuild invalid graph: %v", err)
	}
	rebuilt, found, err := repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(rebuilt.Graph, original.Graph) {
		t.Fatalf("rebuilt graph = %#v, %t, %v", rebuilt.Graph, found, err)
	}
}

func TestGraphMergeCancellationKeepsRunsForRetry(t *testing.T) {
	storage, _ := graphFailureStorage(t)
	repository, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	builder, err := repository.BeginDomainGraph(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := builder.AddPage(t.Context(), "https://source.example/", []hostrank.Citation{{
		TargetURL: "https://target.test/", Confidence: 1,
	}}); err != nil {
		t.Fatal(err)
	}
	if err := builder.flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	base, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx := &graphCancelContext{Context: base, cancel: cancel, remaining: 3}
	if _, err := builder.mergeStoredGraphRuns(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled merge error = %v", err)
	}
	graph, err := builder.Finish(t.Context())
	if err != nil || len(graph.Edges) != 1 || graph.Edges[0].FullPages != 1 {
		t.Fatalf("graph after canceled merge = %#v, %v", graph, err)
	}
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
	maximumName := strings.Repeat("a", maximumCheckpointDomainBytes)
	maximumEncoded := binary.BigEndian.AppendUint16(nil, uint16(len(maximumName)))
	maximumEncoded = append(maximumEncoded, maximumName...)
	oversizedName := maximumName + "a"
	oversizedEncoded := binary.BigEndian.AppendUint16(nil, uint16(len(oversizedName)))
	oversizedEncoded = append(oversizedEncoded, oversizedName...)
	cases := []struct {
		name   string
		names  []byte
		values []byte
		count  int
		valid  bool
	}{
		{"valid", names, values, 1, true},
		{"maximum name", maximumEncoded, values, 1, true},
		{"name above limit", oversizedEncoded, values, 1, false},
		{"short name", []byte{0}, values, 1, false},
		{"short authority", names, values[:15], 1, false},
		{"empty name", []byte{0, 0}, values, 1, false},
		{"oversized name", []byte{0, 4, 'a'}, values, 1, false},
		{"extra names", append(append([]byte{}, names...), 0), values, 1, false},
		{"extra authority", names, append(append([]byte{}, values...), 0), 1, false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			graph := hostrank.DomainGraph{}
			var evidence []hostrank.AuthorityEvidence
			err := decodeGraphDomainChunk(
				&graph,
				&evidence,
				testCase.names,
				testCase.values,
				testCase.count,
			)
			if (err == nil) != testCase.valid {
				t.Fatalf("chunk validity = %v, error = %v", testCase.valid, err)
			}
			if testCase.valid &&
				(len(graph.Domains) != 1 || graph.Domains[0] != string(testCase.names[2:])) {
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

package yagonode

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/rwi"
	"github.com/D4rk4/yago/yagonode/internal/shardvault"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const warmupRemapChild = "YAGO_TEST_RWI_WARMUP_REMAP"

type warmupRemapURLDirectory struct{}

func (warmupRemapURLDirectory) RowsByHash(
	context.Context,
	[]yagomodel.Hash,
) ([]yagomodel.URIMetadataRow, error) {
	return nil, nil
}

func (warmupRemapURLDirectory) MissingURLs(
	context.Context,
	[]yagomodel.Hash,
) ([]yagomodel.Hash, error) {
	return nil, nil
}

func (warmupRemapURLDirectory) Count(context.Context) (int, error) { return 0, nil }

type warmupRemapEngine struct {
	*vault.Vault
	postings *vault.Keyspace[[]byte]
	lengths  *vault.Keyspace[[]byte]
	first    map[string]bool
	arrived  chan string
	proceed  chan struct{}
}

func (e *warmupRemapEngine) Provision(vault.Name) error { return nil }

func (e *warmupRemapEngine) Update(ctx context.Context, fn func(vault.EngineTxn) error) error {
	if err := e.Vault.Update(ctx, func(tx *vault.Txn) error {
		return fn(warmupRemapTxn{tx: tx, engine: e, writable: true})
	}); err != nil {
		return fmt.Errorf("update remap vault: %w", err)
	}
	return nil
}

func (e *warmupRemapEngine) View(ctx context.Context, fn func(vault.EngineTxn) error) error {
	if err := e.Vault.View(ctx, func(tx *vault.Txn) error {
		return fn(warmupRemapTxn{tx: tx, engine: e, background: vault.IsBackgroundRead(ctx)})
	}); err != nil {
		return fmt.Errorf("view remap vault: %w", err)
	}
	return nil
}

type warmupRemapTxn struct {
	tx         *vault.Txn
	engine     *warmupRemapEngine
	writable   bool
	background bool
}

func (tx warmupRemapTxn) Writable() bool { return tx.writable }

func (tx warmupRemapTxn) Bucket(name vault.Name) vault.EngineBucket {
	return warmupRemapBucket{txn: tx, name: name}
}

type warmupRemapBucket struct {
	txn  warmupRemapTxn
	name vault.Name
}

func warmupRemapPostingKey(key vault.Key) vault.Key {
	return append(append(vault.Key(nil), key...), "-remap"...)
}

func (b warmupRemapBucket) Contains(key vault.Key) bool {
	found := b.txn.engine.postings.Contains(b.txn.tx, warmupRemapPostingKey(key))
	if b.txn.background && b.name == rwi.PostingsBucket && b.txn.engine.first[string(key)] {
		b.txn.engine.arrived <- string(key)
		<-b.txn.engine.proceed
	}
	return found
}

func (b warmupRemapBucket) Get(key vault.Key) []byte {
	if b.name == rwi.PostingsBucket {
		key = warmupRemapPostingKey(key)
	}
	value, _ := b.txn.tx.ReadBucketValue(b.name, key)
	return value
}

func (b warmupRemapBucket) Put(key vault.Key, value []byte) error {
	var keyspace *vault.Keyspace[[]byte]
	switch b.name {
	case rwi.PostingsBucket:
		keyspace = b.txn.engine.postings
		key = warmupRemapPostingKey(key)
	case vault.Name("__lengths__"):
		keyspace = b.txn.engine.lengths
	default:
		return fmt.Errorf("unexpected bucket: %s", b.name)
	}
	if err := keyspace.Put(b.txn.tx, key, value); err != nil {
		return fmt.Errorf("write remap bucket: %w", err)
	}
	return nil
}

func (warmupRemapBucket) Delete(vault.Key) error { return errors.New("unexpected delete") }

func (warmupRemapBucket) Scan(vault.Key, func(vault.Key, []byte) (bool, error)) error {
	return errors.New("unexpected scan")
}

type warmupRemapBytesCodec struct{}

func (warmupRemapBytesCodec) Encode(value []byte) ([]byte, error) { return value, nil }
func (warmupRemapBytesCodec) Decode(value []byte) ([]byte, error) { return value, nil }

func warmupRemapEntries() ([]yagomodel.RWIPosting, string, string) {
	sequences := [...]int{193, 18, 60, 105, 144, 359, 467, 490, 49, 285}
	entries := make([]yagomodel.RWIPosting, len(sequences))
	keys := make([]string, len(sequences))
	for position, sequence := range sequences {
		word := yagomodel.WordHash(fmt.Sprintf("synthetic-word-%d", sequence))
		url := yagomodel.WordHash(fmt.Sprintf("synthetic-url-%d", sequence))
		entries[position] = yagomodel.RWIPosting{
			WordHash:   word,
			Properties: map[string]string{yagomodel.ColURLHash: url.String()},
		}
		keys[position] = word.String() + url.String()
	}
	return entries, keys[0], keys[1]
}

func waitWarmupRemaps(t *testing.T) {
	t.Helper()
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(2 * time.Millisecond)
	defer ticker.Stop()
	for {
		stacks := make([]byte, 2<<20)
		n := runtime.Stack(stacks, true)
		if strings.Count(string(stacks[:n]), "go.etcd.io/bbolt.(*DB).mmap(") >= 2 {
			return
		}
		select {
		case <-deadline.C:
			t.Fatal("both shard remaps did not block behind the warmup views")
		case <-ticker.C:
		}
	}
}

func writeWarmupRemapPayload(
	storage *vault.Vault,
	postings *vault.Keyspace[[]byte],
	first, second string,
) ([]byte, error) {
	payload := make([]byte, 2<<20)
	if _, err := rand.Read(payload); err != nil {
		return nil, fmt.Errorf("generate remap payload: %w", err)
	}
	if err := storage.Update(context.Background(), func(tx *vault.Txn) error {
		if err := postings.Put(tx, vault.Key(first), payload); err != nil {
			return fmt.Errorf("write first shard: %w", err)
		}
		if err := postings.Put(tx, vault.Key(second), payload); err != nil {
			return fmt.Errorf("write second shard: %w", err)
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("write shards: %w", err)
	}
	return payload, nil
}

func openWarmupRemapVault(t *testing.T, first, second string) (*warmupRemapEngine, *vault.Vault) {
	t.Helper()
	storage, err := shardvault.Open(filepath.Join(t.TempDir(), "vault"), 0)
	if err != nil {
		t.Fatal(err)
	}
	postings, err := vault.RegisterKeyspace(storage, rwi.PostingsBucket, warmupRemapBytesCodec{})
	if err != nil {
		t.Fatal(err)
	}
	lengths, err := vault.RegisterKeyspace(
		storage,
		vault.Name("__lengths__"),
		warmupRemapBytesCodec{},
	)
	if err != nil {
		t.Fatal(err)
	}
	probe := &warmupRemapEngine{
		Vault:    storage,
		postings: postings,
		lengths:  lengths,
		first:    map[string]bool{first: true, second: true},
		arrived:  make(chan string, 2),
		proceed:  make(chan struct{}),
	}
	observed, err := vault.New(probe)
	if err != nil {
		t.Fatal(err)
	}
	return probe, observed
}

func exerciseWarmupRemapProgress(t *testing.T) {
	t.Helper()
	entries, first, second := warmupRemapEntries()
	probe, observed := openWarmupRemapVault(t, first, second)
	index, intake, _, err := rwi.Open(observed, warmupRemapURLDirectory{}, rwi.Config{})
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	release := func() { once.Do(func() { close(probe.proceed) }) }
	defer release()
	received := make(chan error, 1)
	go func() {
		receipt, receiveErr := intake.Receive(context.Background(), entries)
		if receipt.Busy {
			received <- errors.New("intake returned a busy receipt")
			return
		}
		received <- receiveErr
	}()
	for range 2 {
		select {
		case <-probe.arrived:
		case <-time.After(10 * time.Second):
			t.Fatal("warmup views did not hold both shards")
		}
	}
	type writeResult struct {
		payload []byte
		err     error
	}
	written := make(chan writeResult, 1)
	go func() {
		payload, writeErr := writeWarmupRemapPayload(probe.Vault, probe.postings, first, second)
		written <- writeResult{payload: payload, err: writeErr}
	}()
	waitWarmupRemaps(t)
	release()
	result := <-written
	if result.err != nil {
		t.Fatal(result.err)
	}
	if err := <-received; err != nil {
		t.Fatal(err)
	}
	assertWarmupRemapPayload(t, probe, result.payload, first, second)
	if count, err := index.RWICount(context.Background()); err != nil || count != len(entries) {
		t.Fatalf("posting count = %d, error = %v, want %d", count, err, len(entries))
	}
	if err := observed.Close(); err != nil {
		t.Fatal(err)
	}
}

func assertWarmupRemapPayload(
	t *testing.T,
	probe *warmupRemapEngine,
	payload []byte,
	first, second string,
) {
	t.Helper()
	if err := probe.Vault.View(context.Background(), func(tx *vault.Txn) error {
		for _, key := range []string{first, second} {
			value, found, readErr := probe.postings.Get(tx, vault.Key(key))
			if readErr != nil {
				return fmt.Errorf("read remap payload: %w", readErr)
			}
			if !found || !bytes.Equal(value, payload) {
				return errors.New("remap payload did not persist")
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRWIWarmupProgressDuringShardRemaps(t *testing.T) {
	if os.Getenv(warmupRemapChild) == "1" {
		exerciseWarmupRemapProgress(t)
		return
	}
	if runtime.GOOS != "linux" {
		t.Skip("the remap subprocess requires Linux procfs")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	command := exec.CommandContext(
		ctx,
		"/proc/self/exe",
		"-test.run=^TestRWIWarmupProgressDuringShardRemaps$",
	)
	command.Env = append(os.Environ(), warmupRemapChild+"=1")
	output, err := command.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("warmup and shard writes did not finish: %v\n%s", ctx.Err(), output)
	}
	if err != nil {
		t.Fatalf("warmup remap subprocess failed: %v\n%s", err, output)
	}
}

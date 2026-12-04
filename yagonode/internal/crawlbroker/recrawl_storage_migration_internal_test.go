package crawlbroker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/boltvault"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type relocationFailureEngine struct {
	*scriptedEngine
	mu      sync.Mutex
	failed  chan struct{}
	blocked bool
}

func (*relocationFailureEngine) AtomicUpdates() bool { return true }

func (e *relocationFailureEngine) BucketProvisioned(
	_ context.Context,
	name vault.Name,
) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, found := e.buckets[name]
	return found, nil
}

func (e *relocationFailureEngine) Update(
	ctx context.Context,
	fn func(vault.EngineTxn) error,
) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.scriptedEngine.Update(ctx, func(tx vault.EngineTxn) error {
		return fn(relocationFailureTxn{EngineTxn: tx, engine: e})
	})
}

func (e *relocationFailureEngine) View(ctx context.Context, fn func(vault.EngineTxn) error) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.scriptedEngine.View(ctx, fn)
}

func (e *relocationFailureEngine) Provision(name vault.Name) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.scriptedEngine.Provision(name)
}

func (e *relocationFailureEngine) resumeWrites() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.blocked = false
}

type relocationFailureTxn struct {
	vault.EngineTxn
	engine *relocationFailureEngine
}

func (tx relocationFailureTxn) Bucket(name vault.Name) vault.EngineBucket {
	bucket := tx.EngineTxn.Bucket(name)
	if name != recrawlOrderIndexBucket {
		return bucket
	}
	return relocationFailureBucket{EngineBucket: bucket, engine: tx.engine}
}

type relocationFailureBucket struct {
	vault.EngineBucket
	engine *relocationFailureEngine
}

func (bucket relocationFailureBucket) Put(key vault.Key, value []byte) error {
	if bucket.engine.blocked {
		select {
		case bucket.engine.failed <- struct{}{}:
		default:
		}
		return errors.New("temporary recrawl index failure")
	}
	if err := bucket.EngineBucket.Put(key, value); err != nil {
		return fmt.Errorf("store recrawl test index: %w", err)
	}
	return nil
}

func TestDedicatedMigrationRetriesRecrawlRelocationWithoutRestart(t *testing.T) {
	root := t.TempDir()
	source := openMigrationTestBroker(t, filepath.Join(root, "shared.db"))
	t.Cleanup(func() { closeMigrationTestBroker(source) })
	<-source.broker.relocationDone
	normal := testOrder("normal")
	normal.Requests[0].URL = "https://example.test/normal"
	publishOrders(t, source.broker.Orders, normal, recrawlOrder("pending", false))
	original := migrationOrderBytes(t, source.broker.Orders, 1)

	engine := &relocationFailureEngine{
		scriptedEngine: newScriptedEngine(),
		failed:         make(chan struct{}, 1),
	}
	engine.transactional = true
	target, err := vault.New(engine)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = target.Close() })
	if err := MigrateLegacyStorage(t.Context(), source.storage, target); err != nil {
		t.Fatalf("migrate broker storage: %v", err)
	}
	engine.blocked = true
	broker, err := Open(Config{ListenAddr: "127.0.0.1:0"}, target, nil)
	if err != nil {
		t.Fatalf("open migrated broker: %v", err)
	}
	t.Cleanup(broker.Close)

	select {
	case <-engine.failed:
	case <-time.After(5 * time.Second):
		t.Fatal("relocation did not encounter the temporary failure")
	}
	engine.resumeWrites()
	select {
	case <-broker.relocationDone:
	case <-time.After(10 * time.Second):
		t.Fatal("relocation did not finish after storage recovered")
	}
	requireRecrawlDepth(t, broker.Orders, 1)
	if got := migrationOrderBytes(t, broker.Orders, 1); !bytes.Equal(got, original) {
		t.Fatal("relocation changed the recrawl order bytes")
	}
	for _, want := range []string{"pending", "normal"} {
		if got := leaseOrderName(t, broker.Orders); got != want {
			t.Fatalf("lease = %q, want %q", got, want)
		}
	}
}

func TestDedicatedMigrationRestoresPendingRecrawlIndex(t *testing.T) {
	root := t.TempDir()
	source := openMigrationTestBroker(t, filepath.Join(root, "shared.db"))
	t.Cleanup(func() { closeMigrationTestBroker(source) })
	<-source.broker.relocationDone
	queue := source.broker.Orders
	normal := testOrder("normal")
	normal.Requests[0].URL = "https://example.test/normal"
	publishOrders(t, queue, normal, recrawlOrder("recrawl", false))
	original := migrationOrderBytes(t, queue, 1)
	target := openRecrawlMigrationStorage(t, filepath.Join(root, "dedicated.db"))
	if err := MigrateLegacyStorage(t.Context(), source.storage, target); err != nil {
		t.Fatalf("migrate broker storage: %v", err)
	}
	migrated, err := newDurableOrderQueue(target, DefaultLeaseTTL)
	if err != nil {
		t.Fatal(err)
	}
	if err := migrated.reconcilePriorityIndexes(t.Context()); err != nil {
		t.Fatal(err)
	}
	requireRecrawlDepth(t, migrated, 0)
	if err := migrated.relocateRecrawlOrders(t.Context()); err != nil {
		t.Fatalf("restore recrawl index: %v", err)
	}
	requireRecrawlDepth(t, migrated, 1)
	if got := migrationOrderBytes(t, migrated, 1); !bytes.Equal(got, original) {
		t.Fatal("migration changed the recrawl order bytes")
	}
	for _, want := range []string{"recrawl", "normal"} {
		if got := leaseOrderName(t, migrated); got != want {
			t.Fatalf("lease = %q, want %q", got, want)
		}
	}
}

func TestCompletedDedicatedMigrationDoesNotRestoreRetiredSourceRecrawls(t *testing.T) {
	root := t.TempDir()
	source := openMigrationTestBroker(t, filepath.Join(root, "shared.db"))
	t.Cleanup(func() { closeMigrationTestBroker(source) })
	<-source.broker.relocationDone
	publishOrders(t, source.broker.Orders, recrawlOrder("retired", false))
	target := openRecrawlMigrationStorage(t, filepath.Join(root, "dedicated.db"))
	if err := MigrateLegacyStorage(t.Context(), source.storage, target); err != nil {
		t.Fatal(err)
	}
	migrated, err := newDurableOrderQueue(target, DefaultLeaseTTL)
	if err != nil {
		t.Fatal(err)
	}
	if err := migrated.relocateRecrawlOrders(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := leaseOrderName(t, migrated); got != "retired" {
		t.Fatalf("lease = %q, want retired", got)
	}
	if err := MigrateLegacyStorage(t.Context(), source.storage, target); err != nil {
		t.Fatal(err)
	}
	if err := migrated.relocateRecrawlOrders(t.Context()); err != nil {
		t.Fatal(err)
	}
	requireRecrawlDepth(t, migrated, 0)
	if _, _, found, err := migrated.leasePopForSession(
		t.Context(),
		"worker",
		"",
	); err != nil ||
		found {
		t.Fatalf("lease after completed migration = %t, %v", found, err)
	}
}

func openRecrawlMigrationStorage(t *testing.T, path string) *vault.Vault {
	t.Helper()
	storage, err := boltvault.Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	return storage
}

func migrationOrderBytes(t *testing.T, queue *DurableOrderQueue, sequence uint64) []byte {
	t.Helper()
	var data []byte
	if err := queue.vault.View(t.Context(), func(tx *vault.Txn) error {
		var found bool
		var err error
		data, found, err = queue.orders.Get(tx, orderKey(sequence))
		if err != nil || !found {
			return fmt.Errorf("read pending order: found=%t: %w", found, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return data
}

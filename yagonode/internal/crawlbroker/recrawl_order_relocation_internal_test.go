package crawlbroker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/boltvault"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func seedLegacyRecrawlIndex(
	t *testing.T,
	queue *DurableOrderQueue,
	sequence uint64,
	order yagocrawlcontract.CrawlOrder,
) []byte {
	t.Helper()
	data, err := yagocrawlcontract.MarshalCrawlOrder(order)
	if err != nil {
		t.Fatal(err)
	}
	if err := queue.vault.Update(t.Context(), func(tx *vault.Txn) error {
		key := orderKey(sequence)
		if err := queue.orders.Put(tx, key, data); err != nil {
			return fmt.Errorf("store legacy order: %w", err)
		}
		if err := queue.priorityIndex(order.Priority, false).
			Put(tx, key, priorityIndexMarker); err != nil {
			return fmt.Errorf("store legacy index: %w", err)
		}
		if err := queue.seq.Put(tx, seqKey, sequence+1); err != nil {
			return fmt.Errorf("store legacy sequence: %w", err)
		}
		if err := queue.seq.Put(tx, priorityIndexNextKey, sequence+1); err != nil {
			return fmt.Errorf("store legacy watermark: %w", err)
		}
		if err := queue.seq.Put(
			tx,
			priorityIndexFormatKey,
			priorityIndexFormatVersion,
		); err != nil {
			return fmt.Errorf("store legacy format: %w", err)
		}

		return nil
	}); err != nil {
		t.Fatalf("seed legacy order: %v", err)
	}

	return data
}

func TestRecrawlRelocationResumesAfterRestartAndRunsOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orders.db")
	storage, err := boltvault.Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	queue, err := newDurableOrderQueue(storage, DefaultLeaseTTL)
	if err != nil {
		t.Fatal(err)
	}
	original := make([][]byte, 0, recrawlRelocationPageSize+3)
	for index := range recrawlRelocationPageSize + 3 {
		order := testOrder(fmt.Sprintf("normal-%d", index))
		order.Requests[0].URL = "https://example.test/normal"
		if index == 0 || index == recrawlRelocationPageSize+1 {
			order = recrawlOrder(fmt.Sprintf("recrawl-%d", index), index != 0)
		}
		if index == recrawlRelocationPageSize+2 {
			order = automaticOrder("automatic")
			order.Requests[0].URL = "https://example.test/automatic"
		}
		original = append(original, seedLegacyRecrawlIndex(t, queue, uint64(index), order))
	}
	done, err := queue.relocateRecrawlPage(t.Context())
	if err != nil || done {
		t.Fatalf("first relocation page = %t, %v, want incomplete", done, err)
	}
	requireRecrawlDepth(t, queue, 1)
	if err := storage.Close(); err != nil {
		t.Fatal(err)
	}

	storage, err = boltvault.Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	queue, err = newDurableOrderQueue(storage, DefaultLeaseTTL)
	if err != nil {
		t.Fatal(err)
	}
	if err := queue.relocateRecrawlOrders(t.Context()); err != nil {
		t.Fatalf("resume relocation: %v", err)
	}
	requireRecrawlDepth(t, queue, 2)
	assertRelocatedOrdersUnchanged(t, storage, queue, original)
	seedLegacyRecrawlIndex(t, queue, uint64(len(original)), recrawlOrder("after-marker", false))
	if err := queue.reconcilePriorityIndexes(t.Context()); err != nil {
		t.Fatalf("reconcile after rollback: %v", err)
	}
	workerDone := queue.startRecrawlRelocation(t.Context())
	select {
	case <-workerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("completed relocation did not stop")
	}
	requireRecrawlDepth(t, queue, 2)
	if err := storage.View(t.Context(), func(tx *vault.Txn) error {
		if !queue.normalOrderIndex.Contains(tx, orderKey(uint64(len(original)))) {
			t.Fatal("done marker did not prevent another pass")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func assertRelocatedOrdersUnchanged(
	t *testing.T,
	storage *vault.Vault,
	queue *DurableOrderQueue,
	original [][]byte,
) {
	t.Helper()
	if err := storage.View(t.Context(), func(tx *vault.Txn) error {
		count, err := queue.orders.Len(tx)
		if err != nil || count != len(original) {
			t.Fatalf("canonical order count = %d, %v, want %d", count, err, len(original))
		}
		for index, expected := range original {
			key := orderKey(uint64(index))
			data, found, err := queue.orders.Get(tx, key)
			if err != nil || !found || !bytes.Equal(data, expected) {
				t.Fatalf("order %d changed: found=%t error=%v", index, found, err)
			}
			recrawl := index == 0 || index == recrawlRelocationPageSize+1
			if queue.recrawlOrderIndex.Contains(tx, key) != recrawl {
				t.Fatalf("recrawl index for order %d = %t", index, !recrawl)
			}
			normal := !recrawl && index != recrawlRelocationPageSize+2
			automatic := index == recrawlRelocationPageSize+2
			if queue.normalOrderIndex.Contains(tx, key) != normal ||
				queue.automaticOrderIndex.Contains(tx, key) != automatic {
				t.Fatalf("legacy indexes changed for order %d", index)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRecrawlRelocationKeepsCorrectIndexAndRepairsMissingIndex(t *testing.T) {
	queue := memQueue(t)
	publishOrders(t, queue, recrawlOrder("indexed", false), recrawlOrder("missing", true))
	indexed := migrationOrderBytes(t, queue, 0)
	missing := migrationOrderBytes(t, queue, 1)
	if err := queue.vault.Update(t.Context(), func(tx *vault.Txn) error {
		if _, err := queue.recrawlOrderIndex.Delete(tx, orderKey(1)); err != nil {
			return fmt.Errorf("remove recrawl index: %w", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := queue.relocateRecrawlOrders(t.Context()); err != nil {
		t.Fatal(err)
	}
	requireRecrawlDepth(t, queue, 2)
	if !bytes.Equal(indexed, migrationOrderBytes(t, queue, 0)) ||
		!bytes.Equal(missing, migrationOrderBytes(t, queue, 1)) {
		t.Fatal("relocation changed canonical order bytes")
	}
	for _, want := range []string{"indexed", "missing"} {
		if got := leaseOrderName(t, queue); got != want {
			t.Fatalf("lease = %q, want %q", got, want)
		}
	}
}

func TestRecrawlRelocationLeavesMalformedOrdersUnchangedAndResumes(t *testing.T) {
	queue := memQueue(t)
	data := seedLegacyRecrawlIndex(t, queue, 0, recrawlOrder("valid", false))
	if err := queue.vault.Update(t.Context(), func(tx *vault.Txn) error {
		return queue.orders.Put(tx, orderKey(0), []byte("{"))
	}); err != nil {
		t.Fatal(err)
	}
	if err := queue.relocateRecrawlOrders(t.Context()); err == nil {
		t.Fatal("malformed order did not stop relocation")
	}
	if err := queue.vault.Update(t.Context(), func(tx *vault.Txn) error {
		return queue.orders.Put(tx, orderKey(0), data)
	}); err != nil {
		t.Fatal(err)
	}
	if err := queue.relocateRecrawlOrders(t.Context()); err != nil {
		t.Fatalf("resume after repair: %v", err)
	}
	requireRecrawlDepth(t, queue, 1)
}

func TestRecrawlRelocationRejectsMalformedCursorKey(t *testing.T) {
	queue := memQueue(t)
	seedLegacyRecrawlIndex(t, queue, 0, recrawlOrder("pending", false))
	if err := queue.vault.Update(t.Context(), func(tx *vault.Txn) error {
		for index := range recrawlRelocationPageSize {
			key := vault.Key{1, byte(index)}
			if err := queue.orders.Put(tx, key, []byte(`{"Recrawl":false}`)); err != nil {
				return fmt.Errorf("store malformed key: %w", err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := queue.relocateRecrawlOrders(t.Context()); err == nil {
		t.Fatal("malformed cursor key was accepted")
	}
	requireRecrawlDepth(t, queue, 0)
}

type relocationLogWriter struct {
	output bytes.Buffer
	logged chan struct{}
}

func (writer *relocationLogWriter) Write(data []byte) (int, error) {
	written, _ := writer.output.Write(data)
	select {
	case writer.logged <- struct{}{}:
	default:
	}
	return written, nil
}

func TestRecrawlRelocationLogsFailureAndStopsOnCancellation(t *testing.T) {
	queue := memQueue(t)
	seedLegacyRecrawlIndex(t, queue, 0, recrawlOrder("pending", false))
	if err := queue.vault.Update(t.Context(), func(tx *vault.Txn) error {
		return queue.orders.Put(tx, orderKey(0), []byte("{"))
	}); err != nil {
		t.Fatal(err)
	}
	output := &relocationLogWriter{logged: make(chan struct{}, 1)}
	logger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(output, nil)))
	t.Cleanup(func() { slog.SetDefault(logger) })
	ctx, cancel := context.WithCancel(t.Context())
	done := queue.startRecrawlRelocation(ctx)
	select {
	case <-output.logged:
	case <-time.After(5 * time.Second):
		cancel()
		<-done
		t.Fatal("relocation failure was not logged")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("relocation did not stop after cancellation")
	}
	if !strings.Contains(output.output.String(), msgRecrawlRelocationFailed) {
		t.Fatalf("relocation failure log = %q", output.output.String())
	}
	requireRecrawlDepth(t, queue, 0)
	if err := queue.vault.View(t.Context(), func(tx *vault.Txn) error {
		if !queue.normalOrderIndex.Contains(tx, orderKey(0)) {
			t.Fatal("failed relocation removed the source index")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRecrawlRelocationSurfacesStorageFailures(t *testing.T) {
	for _, failure := range []string{
		"marker", "cursor", "page", "order-read", "target", "source", "done", "cursor-write",
	} {
		t.Run(failure, func(t *testing.T) {
			fixture := scriptedQueue(t)
			fixture.engine.transactional = true
			seedLegacyRecrawlIndex(t, fixture.queue, 0, recrawlOrder("first", false))
			switch failure {
			case "marker":
				fixture.engine.buckets[recrawlRelocationBucket][string(recrawlRelocationDoneKey)] = []byte{
					1,
				}
			case "cursor":
				fixture.engine.buckets[recrawlRelocationBucket][string(recrawlRelocationCursorKey)] = []byte{
					1,
				}
			case "page":
				fixture.engine.scanErrors[orderBucket] = errors.New("page failed")
			case "order-read":
				fixture.engine.readErrors[orderBucket] = errors.New("read failed")
			case "target":
				fixture.engine.putErrors[recrawlOrderIndexBucket] = errors.New("write failed")
			case "source":
				fixture.engine.deleteErrors[normalOrderIndexBucket] = errors.New("delete failed")
			case "done":
				fixture.engine.putKeyErrors[recrawlRelocationBucket] = map[string]error{
					string(recrawlRelocationDoneKey): errors.New("write failed"),
				}
			case "cursor-write":
				for index := 1; index <= recrawlRelocationPageSize; index++ {
					order := testOrder(fmt.Sprintf("normal-%d", index))
					order.Requests[0].URL = "https://example.test/normal"
					seedLegacyRecrawlIndex(t, fixture.queue, uint64(index), order)
				}
				fixture.engine.putKeyErrors[recrawlRelocationBucket] = map[string]error{
					string(recrawlRelocationCursorKey): errors.New("write failed"),
				}
			}
			if err := fixture.queue.relocateRecrawlOrders(context.Background()); err == nil {
				t.Fatal("storage failure was hidden")
			}
			if err := fixture.queue.vault.View(t.Context(), func(tx *vault.Txn) error {
				if !fixture.queue.normalOrderIndex.Contains(tx, orderKey(0)) {
					t.Fatal("failed relocation lost the source entry")
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

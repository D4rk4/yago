package crawlbroker

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const recrawlRelocationBucket vault.Name = "crawlrecrawlrelocation"

const (
	recrawlRelocationPageSize   = 256
	recrawlRelocationRetryDelay = time.Second
	msgRecrawlRelocationFailed  = "recrawl order relocation failed"
)

var (
	recrawlRelocationCursorKey = vault.Key("recrawlRelocationCursor")
	recrawlRelocationDoneKey   = vault.Key("recrawlRelocationDone")
)

func (q *DurableOrderQueue) relocateRecrawlOrders(ctx context.Context) error {
	for {
		done, err := q.relocateRecrawlPage(ctx)
		if err != nil {
			return fmt.Errorf("relocate recrawl orders: %w", err)
		}
		if done {
			return nil
		}
	}
}

func (q *DurableOrderQueue) relocateRecrawlPage(ctx context.Context) (bool, error) {
	var done, moved bool
	err := q.vault.Update(ctx, func(tx *vault.Txn) error {
		var err error
		done, moved, err = q.relocateRecrawlPageTx(tx)

		return err
	})
	if err != nil {
		return false, fmt.Errorf("commit recrawl relocation page: %w", err)
	}
	if moved {
		q.signal()
	}

	return done, nil
}

func (q *DurableOrderQueue) relocateRecrawlPageTx(tx *vault.Txn) (bool, bool, error) {
	_, markerFound, err := q.recrawlRelocation.Get(tx, recrawlRelocationDoneKey)
	if err != nil {
		return false, false, fmt.Errorf("read recrawl relocation marker: %w", err)
	}
	if markerFound {
		return true, false, nil
	}
	cursor, found, err := q.recrawlRelocation.Get(tx, recrawlRelocationCursorKey)
	if err != nil {
		return false, false, fmt.Errorf("read recrawl relocation cursor: %w", err)
	}
	var after vault.Key
	if found {
		after = orderKey(cursor)
	}
	page, err := tx.ReadBucketKeyPage(orderBucket, after, recrawlRelocationPageSize)
	if err != nil {
		return false, false, fmt.Errorf("read recrawl relocation page: %w", err)
	}
	moved, err := q.relocateRecrawlKeysTx(tx, page.Keys)
	if err != nil {
		return false, false, err
	}
	if !page.More {
		if err := q.recrawlRelocation.Put(tx, recrawlRelocationDoneKey, 1); err != nil {
			return false, false, fmt.Errorf("store recrawl relocation marker: %w", err)
		}

		return true, moved, nil
	}
	cursor, err = (sequenceCodec{}).Decode(page.Keys[len(page.Keys)-1])
	if err != nil {
		return false, false, fmt.Errorf("decode recrawl relocation cursor: %w", err)
	}
	if err := q.recrawlRelocation.Put(tx, recrawlRelocationCursorKey, cursor); err != nil {
		return false, false, fmt.Errorf("store recrawl relocation cursor: %w", err)
	}

	return false, moved, nil
}

func (q *DurableOrderQueue) relocateRecrawlKeysTx(tx *vault.Txn, keys []vault.Key) (bool, error) {
	moved := false
	for _, key := range keys {
		data, _, err := q.orders.Get(tx, key)
		if err != nil {
			return false, fmt.Errorf("read recrawl order: %w", err)
		}
		var order struct {
			Recrawl bool
		}
		if err := json.Unmarshal(data, &order); err != nil {
			return false, fmt.Errorf("decode recrawl order marker: %w", err)
		}
		if !order.Recrawl {
			continue
		}
		changed, err := q.relocateRecrawlKeyTx(tx, key)
		if err != nil {
			return false, err
		}
		moved = moved || changed
	}

	return moved, nil
}

func (q *DurableOrderQueue) relocateRecrawlKeyTx(tx *vault.Txn, key vault.Key) (bool, error) {
	changed := !q.recrawlOrderIndex.Contains(tx, key)
	if changed {
		if err := q.recrawlOrderIndex.Put(tx, key, priorityIndexMarker); err != nil {
			return false, fmt.Errorf("store recrawl order index: %w", err)
		}
	}
	for _, index := range []*vault.Collection[[]byte]{q.normalOrderIndex, q.automaticOrderIndex} {
		removed, err := index.Delete(tx, key)
		if err != nil {
			return false, fmt.Errorf("delete legacy recrawl index: %w", err)
		}
		changed = changed || removed
	}
	return changed, nil
}

func (q *DurableOrderQueue) startRecrawlRelocation(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		q.runRecrawlRelocation(ctx)
	}()

	return done
}

func (q *DurableOrderQueue) runRecrawlRelocation(ctx context.Context) {
	for {
		err := q.relocateRecrawlOrders(ctx)
		if err == nil || ctx.Err() != nil {
			return
		}
		slog.WarnContext(ctx, msgRecrawlRelocationFailed, slog.Any("error", err))
		timer := time.NewTimer(recrawlRelocationRetryDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

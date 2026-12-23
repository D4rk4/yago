// Package transfertally keeps the running and persisted totals of this peer's
// YaCy index exchange for the advertised seed statistics.
package transfertally

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"sync"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const tallyBucket vault.Name = "transfertally"

var ErrBadTransferTally = fmt.Errorf("bad transfer tally")

type Totals struct {
	SentWords     int64
	ReceivedWords int64
	SentURLs      int64
	ReceivedURLs  int64
}

var (
	sentWordsKey     = vault.Key("sentWords")
	receivedWordsKey = vault.Key("receivedWords")
	sentURLsKey      = vault.Key("sentURLs")
	receivedURLsKey  = vault.Key("receivedURLs")
)

type totalCodec struct{}

func (totalCodec) Encode(value int64) ([]byte, error) {
	return []byte(strconv.FormatInt(value, 10)), nil
}

func (totalCodec) Decode(raw []byte) (int64, error) {
	value, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: total %q", ErrBadTransferTally, raw)
	}
	if value < 0 {
		return 0, fmt.Errorf("%w: total %q", ErrBadTransferTally, raw)
	}

	return value, nil
}

type Tally struct {
	totals  *vault.Collection[int64]
	vault   *vault.Vault
	flush   sync.Mutex
	ledger  transferLedger
	loadErr error
}

func Open(ctx context.Context, v *vault.Vault) (*Tally, error) {
	totals, err := vault.Register(v, tallyBucket, totalCodec{})
	if err != nil {
		return nil, fmt.Errorf("register transfer tally: %w", err)
	}

	tally := &Tally{totals: totals, vault: v}
	tally.loadErr = tally.loadPersisted(ctx)
	if tally.loadErr != nil {
		slog.WarnContext(ctx, "transfer tally load failed", slog.Any("error", tally.loadErr))
	}

	return tally, nil
}

func (t *Tally) AddSentWords(ctx context.Context, n int) error {
	return t.add(ctx, sentWords, n)
}

func (t *Tally) AddReceivedWords(ctx context.Context, n int) error {
	return t.add(ctx, receivedWords, n)
}

func (t *Tally) AddSentURLs(ctx context.Context, n int) error {
	return t.add(ctx, sentURLs, n)
}

func (t *Tally) AddReceivedURLs(ctx context.Context, n int) error {
	return t.add(ctx, receivedURLs, n)
}

func (t *Tally) add(ctx context.Context, counter transferCounter, n int) error {
	if n <= 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("add transfer total: %w", err)
	}
	t.ledger.add(counter, int64(n))

	return nil
}

func (t *Tally) Flush(ctx context.Context) error {
	t.flush.Lock()
	defer t.flush.Unlock()

	for counter, delta := range t.ledger.takePending() {
		if delta == 0 {
			continue
		}
		if err := t.flushDelta(ctx, transferKeys[counter], delta); err != nil {
			t.ledger.returnUnpersisted()

			return fmt.Errorf("flush transfer totals: %w", err)
		}
		t.ledger.confirmPersisted(transferCounter(counter))
	}

	return nil
}

func (t *Tally) flushDelta(ctx context.Context, key vault.Key, delta int64) error {
	err := t.vault.Update(ctx, func(tx *vault.Txn) error {
		current, _, err := t.totals.Get(tx, key)
		if err != nil {
			return fmt.Errorf("read transfer total %s: %w", key, err)
		}
		if err := t.totals.Put(tx, key, current+delta); err != nil {
			return fmt.Errorf("store transfer total %s: %w", key, err)
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("flush transfer total %s: %w", key, err)
	}

	return nil
}

func (t *Tally) Totals(ctx context.Context) (Totals, error) {
	if err := ctx.Err(); err != nil {
		return Totals{}, fmt.Errorf("transfer totals: %w", err)
	}
	if t.loadErr != nil {
		return Totals{}, fmt.Errorf("transfer totals: %w", t.loadErr)
	}

	return t.ledger.totals(), nil
}

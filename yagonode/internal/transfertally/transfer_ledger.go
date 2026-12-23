package transfertally

import (
	"context"
	"fmt"
	"sync"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type transferCounter int

const (
	sentWords transferCounter = iota
	receivedWords
	sentURLs
	receivedURLs
	transferCounters
)

var transferKeys = [transferCounters]vault.Key{
	sentWords:     sentWordsKey,
	receivedWords: receivedWordsKey,
	sentURLs:      sentURLsKey,
	receivedURLs:  receivedURLsKey,
}

type transferAmounts [transferCounters]int64

type transferLedger struct {
	mutex     sync.Mutex
	persisted transferAmounts
	inFlight  transferAmounts
	pending   transferAmounts
}

func (l *transferLedger) add(counter transferCounter, amount int64) {
	l.mutex.Lock()
	defer l.mutex.Unlock()

	l.pending[counter] += amount
}

func (l *transferLedger) takePending() transferAmounts {
	l.mutex.Lock()
	defer l.mutex.Unlock()

	l.inFlight, l.pending = l.pending, transferAmounts{}

	return l.inFlight
}

func (l *transferLedger) confirmPersisted(counter transferCounter) {
	l.mutex.Lock()
	defer l.mutex.Unlock()

	l.persisted[counter] += l.inFlight[counter]
	l.inFlight[counter] = 0
}

func (l *transferLedger) returnUnpersisted() {
	l.mutex.Lock()
	defer l.mutex.Unlock()

	for counter, amount := range l.inFlight {
		l.pending[counter] += amount
	}
	l.inFlight = transferAmounts{}
}

func (l *transferLedger) totals() Totals {
	l.mutex.Lock()
	defer l.mutex.Unlock()

	var sum transferAmounts
	for counter := range sum {
		sum[counter] = l.persisted[counter] + l.inFlight[counter] + l.pending[counter]
	}

	return Totals{
		SentWords:     sum[sentWords],
		ReceivedWords: sum[receivedWords],
		SentURLs:      sum[sentURLs],
		ReceivedURLs:  sum[receivedURLs],
	}
}

func (t *Tally) loadPersisted(ctx context.Context) error {
	err := t.vault.View(ctx, func(tx *vault.Txn) error {
		for counter, key := range transferKeys {
			value, _, err := t.totals.Get(tx, key)
			if err != nil {
				return fmt.Errorf("read transfer total %s: %w", key, err)
			}
			t.ledger.persisted[counter] = value
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("load transfer totals: %w", err)
	}

	return nil
}

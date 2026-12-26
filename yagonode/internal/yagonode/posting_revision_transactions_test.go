package yagonode

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type transactionCountingEngine struct {
	*ctrlEngine
	transactions atomic.Int64
}

func (e *transactionCountingEngine) Update(
	ctx context.Context,
	apply func(vault.EngineTxn) error,
) error {
	e.transactions.Add(1)

	return e.ctrlEngine.Update(ctx, func(tx vault.EngineTxn) error {
		return apply(lastKeyTransaction{tx})
	})
}

func (e *transactionCountingEngine) View(
	ctx context.Context,
	read func(vault.EngineTxn) error,
) error {
	return e.ctrlEngine.View(ctx, func(tx vault.EngineTxn) error {
		return read(lastKeyTransaction{tx})
	})
}

type lastKeyTransaction struct {
	vault.EngineTxn
}

func (t lastKeyTransaction) Bucket(name vault.Name) vault.EngineBucket {
	return lastKeyBucket{t.EngineTxn.Bucket(name).(*ctrlBucket)}
}

type lastKeyBucket struct {
	*ctrlBucket
}

func (b lastKeyBucket) LastKey() (vault.Key, error) {
	return vault.Key(slices.Max(append(slices.Collect(maps.Keys(b.data)), ""))), nil
}

func pageGroup(
	t *testing.T,
	pages int,
	observedAt time.Time,
	words ...string,
) []yagocrawlcontract.IngestBatch {
	t.Helper()
	group := make([]yagocrawlcontract.IngestBatch, pages)
	for number := range group {
		page := fmt.Sprintf("https://example.test/page-%d", number)
		hash, err := yagomodel.HashURL(page)
		if err != nil {
			t.Fatal(err)
		}
		group[number] = yagocrawlcontract.IngestBatch{
			SourceURL: page, ObservedAt: observedAt,
			ObservationID: observedAt.Format(time.RFC3339Nano),
		}
		for _, word := range words {
			group[number].Postings = append(group[number].Postings, yagomodel.RWIPosting{
				WordHash:   yagomodel.WordHash(word),
				Properties: map[string]string{yagomodel.ColURLHash: hash.Hash().String()},
			})
		}
	}

	return group
}

func TestStalePostingsLeaveWithoutATransactionOfTheirOwn(t *testing.T) {
	engine := &transactionCountingEngine{ctrlEngine: newCtrlEngine()}
	storageVault, err := vault.New(engine)
	if err != nil {
		t.Fatal(err)
	}
	storage, err := openNodeStorage(t.Context(), storageVault, "")
	if err != nil {
		t.Fatal(err)
	}
	stream := make(conditionalIngestStream, 4)
	ingest, err := openCrawlIngestRuntime(crawlConfig{}, storage, storageVault, stream)
	if err != nil {
		t.Fatal(err)
	}
	observedAt := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, pages := range []int{1, 4} {
		for _, words := range [][]string{{"stale", "kept"}, {"kept", "new"}} {
			observedAt = observedAt.Add(time.Hour)
			settled := make(chan string, pages)
			for _, batch := range pageGroup(t, pages, observedAt, words...) {
				stream <- redirectSettlingDelivery(batch, settled)
			}
			engine.transactions.Store(0)
			verifyRedirectSettlements(t, ingest.consumer, settled, pages)
			if transactions := engine.transactions.Load(); transactions != 2 {
				t.Fatalf("%d pages with words %v = %d transactions", pages, words, transactions)
			}
		}
	}
}

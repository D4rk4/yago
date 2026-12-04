package crawlbroker

import (
	"context"
	"encoding/binary"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const (
	orderBucket                vault.Name = "crawlorders"
	normalOrderIndexBucket     vault.Name = "crawlordersnormal"
	automaticOrderIndexBucket  vault.Name = "crawlordersautomatic"
	recrawlOrderIndexBucket    vault.Name = "crawlordersrecrawl"
	seqBucket                  vault.Name = "crawlorderseq"
	idempotencyBucket          vault.Name = "crawlorderkeys"
	activeDiscoveryKeyBucket   vault.Name = "crawldiscoveryactive"
	pendingDiscoveryKeyBucket  vault.Name = "crawldiscoverypending"
	leasedDiscoveryKeyBucket   vault.Name = "crawldiscoveryleased"
	discoveryIntentBucket      vault.Name = "crawldiscoveryintents"
	discoverySettlementBucket  vault.Name = "crawldiscoverysettlements"
	priorityIndexFormatVersion uint64     = 1
)

var (
	seqKey                 = vault.Key("next")
	priorityIndexNextKey   = vault.Key("priorityIndexNext")
	priorityIndexFormatKey = vault.Key("priorityIndexFormat")
	priorityIndexMarker    = []byte{1}
	marshalCrawlOrder      = yagocrawlcontract.MarshalCrawlOrder
	beforeQueueWait        = func() {}
)

type orderCodec struct{}

func (orderCodec) Encode(v []byte) ([]byte, error) { return v, nil }

func (orderCodec) Decode(raw []byte) ([]byte, error) { return raw, nil }

type sequenceCodec struct{}

func (sequenceCodec) Encode(v uint64) ([]byte, error) {
	buf := make([]byte, 8)
	binary.BigEndian.PutUint64(buf, v)

	return buf, nil
}

func (sequenceCodec) Decode(raw []byte) (uint64, error) {
	if len(raw) != 8 {
		return 0, fmt.Errorf("decode order sequence: length %d", len(raw))
	}

	return binary.BigEndian.Uint64(raw), nil
}

// DurableOrderQueue is a FIFO of crawl orders persisted in the node's storage so
// queued orders survive a node restart and stay claimable across crawler
// restarts. Orders move from the pending FIFO into a leased state when streamed
// to a worker; a lease is settled by an ack, requeued by a nak, and reclaimed
// when it expires without a heartbeat.
type DurableOrderQueue struct {
	vault                    *vault.Vault
	orders                   *vault.Collection[[]byte]
	normalOrderIndex         *vault.Collection[[]byte]
	automaticOrderIndex      *vault.Collection[[]byte]
	recrawlOrderIndex        *vault.Collection[[]byte]
	recrawlRelocation        *vault.Collection[uint64]
	seq                      *vault.Collection[uint64]
	keys                     *vault.Collection[uint64]
	activeDiscoveryKeys      *vault.Collection[uint64]
	pendingDiscoveryKeys     *vault.Collection[[]byte]
	leasedDiscoveryKeys      *vault.Collection[[]byte]
	discoveryIntents         *vault.Collection[[]byte]
	discoverySettlements     *vault.Collection[automaticDiscoverySettlementIntent]
	leases                   *vault.Collection[leaseRecord]
	workerLeases             *workerLeaseCatalog
	leaseSettlements         *vault.Collection[leaseSettlementRecord]
	leaseSettlementOrder     *vault.Collection[[]byte]
	leaseSettlementExpiry    *vault.Collection[[]byte]
	leaseControlTargets      *vault.Collection[leaseControlTarget]
	completedControlTargets  *vault.Collection[leaseControlTarget]
	terminalSettlementSecret []byte
	leaseTTL                 time.Duration
	notify                   chan struct{}
	prioritizeAutomatic      atomic.Bool
	notificationMu           sync.Mutex
	leaseMutation            sync.RWMutex
	growthAdmission          GrowthAdmission
	discoveryAdmission       sync.Mutex
}

func newDurableOrderQueue(
	v *vault.Vault,
	leaseTTL time.Duration,
	admissions ...GrowthAdmission,
) (*DurableOrderQueue, error) {
	collections, err := registerOrderQueueCollections(v)
	if err != nil {
		return nil, err
	}

	queue := &DurableOrderQueue{
		vault:                    v,
		orders:                   collections.orders,
		normalOrderIndex:         collections.normalOrderIndex,
		automaticOrderIndex:      collections.automaticOrderIndex,
		recrawlOrderIndex:        collections.recrawlOrderIndex,
		recrawlRelocation:        collections.recrawlRelocation,
		seq:                      collections.sequence,
		keys:                     collections.idempotencyKeys,
		activeDiscoveryKeys:      collections.activeDiscoveryKeys,
		pendingDiscoveryKeys:     collections.pendingDiscoveryKeys,
		leasedDiscoveryKeys:      collections.leasedDiscoveryKeys,
		discoveryIntents:         collections.discoveryIntents,
		discoverySettlements:     collections.discoverySettlements,
		leases:                   collections.leases,
		leaseSettlements:         collections.leaseSettlements,
		leaseSettlementOrder:     collections.leaseSettlementOrder,
		leaseSettlementExpiry:    collections.leaseSettlementExpiry,
		leaseControlTargets:      collections.leaseControlTargets,
		completedControlTargets:  collections.completedControlTargets,
		terminalSettlementSecret: collections.terminalSettlementSecret,
		leaseTTL:                 leaseTTL,
		notify:                   make(chan struct{}),
	}
	if err := queue.reconcileAutomaticDiscoveryIntents(context.Background()); err != nil {
		return nil, err
	}
	if err := queue.reconcileAutomaticDiscoveryLeases(context.Background()); err != nil {
		return nil, err
	}
	if err := queue.reconcileAutomaticDiscoverySettlements(context.Background()); err != nil {
		return nil, err
	}
	queue.workerLeases, err = loadWorkerLeaseCatalog(
		context.Background(),
		v,
		collections.leases,
	)
	if err != nil {
		return nil, err
	}
	if len(admissions) > 0 {
		queue.growthAdmission = admissions[0]
	}
	queue.prioritizeAutomatic.Store(true)

	return queue, nil
}

// Publish enqueues a crawl order for delivery without idempotency. It satisfies
// the crawl dispatch endpoint's order queue port through PublishOnce.
func (q *DurableOrderQueue) Publish(ctx context.Context, order yagocrawlcontract.CrawlOrder) error {
	_, err := q.PublishOnce(ctx, "", order)

	return err
}

// PublishOnce enqueues a crawl order for delivery. When key is non-empty and has
// already been accepted, nothing is enqueued and duplicate is true, so a retried
// crawl-start request with the same idempotency key does not create a second
// order. An empty key disables idempotency and always enqueues.
func (q *DurableOrderQueue) PublishOnce(
	ctx context.Context,
	key string,
	order yagocrawlcontract.CrawlOrder,
) (bool, error) {
	data, err := marshalCrawlOrder(order)
	if err != nil {
		return false, fmt.Errorf("encode crawl order: %w", err)
	}
	if key != "" && order.Priority == yagocrawlcontract.CrawlOrderPriorityAutomaticDiscovery {
		return q.publishAutomaticDiscovery(ctx, key, data)
	}

	return q.publishEncodedOrder(ctx, key, data, order.Priority, order.Recrawl)
}

func (q *DurableOrderQueue) publishEncodedOrder(
	ctx context.Context,
	key string,
	data []byte,
	priority yagocrawlcontract.CrawlOrderPriority,
	recrawl bool,
) (bool, error) {
	duplicate, err := q.admitOrderGrowth(ctx, key)
	if err != nil {
		return false, fmt.Errorf("enqueue crawl order: %w", err)
	}
	if duplicate {
		return true, nil
	}

	duplicate = false
	if err := q.vault.Update(ctx, func(tx *vault.Txn) error {
		if key != "" {
			_, seen, err := q.keys.Get(tx, vault.Key(key))
			if err != nil {
				return fmt.Errorf("read idempotency key: %w", err)
			}
			if seen {
				duplicate = true

				return nil
			}
		}
		seq, err := q.enqueueTx(tx, data, priority, recrawl)
		if err != nil {
			return err
		}
		if key != "" {
			if err := q.keys.Put(tx, vault.Key(key), seq); err != nil {
				return fmt.Errorf("record idempotency key: %w", err)
			}
		}

		return nil
	}); err != nil {
		return false, fmt.Errorf("enqueue crawl order: %w", err)
	}
	if !duplicate {
		q.signal()
	}

	return duplicate, nil
}

func (q *DurableOrderQueue) enqueueTx(
	tx *vault.Txn,
	data []byte,
	priority yagocrawlcontract.CrawlOrderPriority,
	recrawl bool,
) (uint64, error) {
	next, _, err := q.seq.Get(tx, seqKey)
	if err != nil {
		return 0, fmt.Errorf("read order sequence: %w", err)
	}
	key := orderKey(next)
	if err := q.orders.Put(tx, key, data); err != nil {
		return 0, fmt.Errorf("store crawl order: %w", err)
	}
	if err := q.priorityIndex(priority, recrawl).Put(tx, key, priorityIndexMarker); err != nil {
		return 0, fmt.Errorf("store crawl order priority: %w", err)
	}
	if err := q.seq.Put(tx, seqKey, next+1); err != nil {
		return 0, fmt.Errorf("advance order sequence: %w", err)
	}
	if err := q.seq.Put(tx, priorityIndexNextKey, next+1); err != nil {
		return 0, fmt.Errorf("advance crawl order priority index: %w", err)
	}

	return next, nil
}

func (q *DurableOrderQueue) signal() {
	q.notificationMu.Lock()
	defer q.notificationMu.Unlock()
	if q.notify != nil {
		close(q.notify)
	}
	q.notify = make(chan struct{})
}

func (q *DurableOrderQueue) changes() <-chan struct{} {
	q.notificationMu.Lock()
	defer q.notificationMu.Unlock()
	return q.notify
}

func orderKey(seq uint64) vault.Key {
	buf := make([]byte, 8)
	binary.BigEndian.PutUint64(buf, seq)

	return vault.Key(buf)
}

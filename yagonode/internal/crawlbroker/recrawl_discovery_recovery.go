package crawlbroker

import (
	"fmt"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func (q *DurableOrderQueue) automaticDiscoverySequenceInIndexTx(
	tx *vault.Txn,
	key string,
	index *vault.Collection[[]byte],
) (uint64, bool, error) {
	var sequence uint64
	found := false
	if err := index.Scan(tx, nil, func(orderSequence vault.Key, _ []byte) (bool, error) {
		data, pending, err := q.orders.Get(tx, orderSequence)
		if err != nil {
			return false, fmt.Errorf("read untracked crawl discovery: %w", err)
		}
		if !pending {
			return true, nil
		}
		matches, err := automaticDiscoveryIndexMatch(data, key, index == q.recrawlOrderIndex)
		if err != nil || !matches {
			return !matches, err
		}
		sequence, err = (sequenceCodec{}).Decode(orderSequence)
		if err != nil {
			return false, fmt.Errorf("decode untracked crawl discovery sequence: %w", err)
		}
		found = true

		return false, nil
	}); err != nil {
		return 0, false, fmt.Errorf("scan untracked crawl discovery: %w", err)
	}

	return sequence, found, nil
}

func automaticDiscoveryIndexMatch(data []byte, key string, recrawl bool) (bool, error) {
	if recrawl {
		order, err := yagocrawlcontract.UnmarshalCrawlOrder(data)
		if err != nil {
			return false, fmt.Errorf("decode outstanding crawl order: %w", err)
		}
		if order.Priority != yagocrawlcontract.CrawlOrderPriorityAutomaticDiscovery {
			return false, nil
		}
	}

	return crawlOrderRequestsURL(data, key)
}

package crawlresults

import (
	"context"
	"fmt"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/rwi"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type liveWordsByURL map[yagomodel.Hash]map[yagomodel.Hash]struct{}

type staleTransactionSweeper interface {
	PurgeStalePostingsInTx(
		tx *vault.Txn,
		liveByURL map[yagomodel.Hash]map[yagomodel.Hash]struct{},
	) (int, error)
}

type stalePostingReplacement struct {
	postings rwi.PostingRevisionReceiver
	sweeper  staleTransactionSweeper
	live     liveWordsByURL
	awaited  int
}

func (r *stalePostingReplacement) Receive(
	ctx context.Context,
	entries []yagomodel.RWIPosting,
) (rwi.Receipt, error) {
	r.awaited -= len(entries)
	receipt, err := r.postings.ReceiveRevision(ctx, entries, func(tx *vault.Txn) error {
		if r.awaited > 0 {
			return nil
		}
		if _, err := r.sweeper.PurgeStalePostingsInTx(tx, r.live); err != nil {
			return fmt.Errorf("sweep stale postings: %w", err)
		}

		return nil
	})
	if err != nil {
		return receipt, fmt.Errorf("replace stale postings: %w", err)
	}

	return receipt, nil
}

func (c *IngestConsumer) replaceStoredPostings(
	ctx context.Context,
	group []IngestDelivery,
) []IngestDelivery {
	group, receiver := c.replacingPostingReceiver(ctx, group)
	if len(group) == 0 {
		return nil
	}
	postings := make([]yagomodel.RWIPosting, 0, len(group))
	for _, delivery := range group {
		postings = append(postings, delivery.Batch.Postings...)
	}
	receipt, err := receivePostingChunks(ctx, receiver, postings)
	if err != nil {
		c.redeliverGroup(ctx, group, "posting store", err)

		return nil
	}
	if receipt.Busy {
		c.redeliverGroup(ctx, group, "posting store at capacity", nil)

		return nil
	}

	return group
}

func (c *IngestConsumer) replacingPostingReceiver(
	ctx context.Context,
	group []IngestDelivery,
) ([]IngestDelivery, rwi.PostingReceiver) {
	postings, revisable := c.postings.(rwi.PostingRevisionReceiver)
	sweeper, combinable := c.stale.(staleTransactionSweeper)
	if !revisable || !combinable {
		return c.sweepStaleGroup(ctx, group), c.postings
	}
	kept, live := c.liveWords(ctx, group)
	replacement := &stalePostingReplacement{postings: postings, sweeper: sweeper, live: live}
	for _, delivery := range kept {
		replacement.awaited += len(delivery.Batch.Postings)
	}

	return kept, replacement
}

func (c *IngestConsumer) liveWords(
	ctx context.Context,
	group []IngestDelivery,
) ([]IngestDelivery, liveWordsByURL) {
	live := make(liveWordsByURL, len(group))
	kept := group[:0]
	for _, delivery := range group {
		batch := delivery.Batch
		if len(batch.Postings) == 0 {
			kept = append(kept, delivery)

			continue
		}
		urlHash, err := c.hashURL(batch.SourceURL)
		if err != nil {
			c.redeliver(ctx, delivery, batch.SourceURL, "stale posting sweep", err)

			continue
		}
		words := make(map[yagomodel.Hash]struct{}, len(batch.Postings))
		for _, posting := range batch.Postings {
			words[posting.WordHash] = struct{}{}
		}
		live[urlHash.Hash()] = words
		kept = append(kept, delivery)
	}

	return kept, live
}

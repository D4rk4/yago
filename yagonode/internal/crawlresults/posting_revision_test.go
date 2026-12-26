package crawlresults_test

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"testing"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/crawlresults"
	"github.com/D4rk4/yago/yagonode/internal/rwi"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type revisionPostingReceiver struct {
	recordingPostingReceiver
	revisions []int
}

func (r *revisionPostingReceiver) ReceiveRevision(
	_ context.Context,
	entries []yagomodel.RWIPosting,
	dropStale func(*vault.Txn) error,
) (rwi.Receipt, error) {
	if len(entries) == 0 {
		return r.receipt, r.err
	}
	r.revisions = append(r.revisions, len(entries))
	if err := dropStale(nil); err != nil {
		return rwi.Receipt{}, err
	}

	return r.receipt, r.err
}

type transactionSweeper struct {
	batchGroupSweeper
	live []map[yagomodel.Hash]map[yagomodel.Hash]struct{}
	err  error
}

func (s *transactionSweeper) PurgeStalePostingsInTx(
	_ *vault.Txn,
	live map[yagomodel.Hash]map[yagomodel.Hash]struct{},
) (int, error) {
	if len(live) > 0 {
		s.live = append(s.live, live)
	}

	return 0, s.err
}

func absorbRevisions(
	t *testing.T,
	postings *revisionPostingReceiver,
	sweeper *transactionSweeper,
	batches ...yagocrawlcontract.IngestBatch,
) *settleCounter {
	t.Helper()
	stream := &fakeStream{out: make(chan crawlresults.IngestDelivery, len(batches))}
	consumer := crawlresults.NewIngestConsumer(
		stream, &recordingDocumentReceiver{}, &recordingURLReceiver{}, postings,
	)
	consumer.SweepStalePostings(sweeper)
	var wg sync.WaitGroup
	counter := &settleCounter{}
	for _, batch := range batches {
		stream.out <- groupDelivery(batch, &wg, counter, nil)
	}
	drainGroup(consumer, &wg)

	return counter
}

func revisionBatch(url string, words, postings int) yagocrawlcontract.IngestBatch {
	batch := yagocrawlcontract.IngestBatch{SourceURL: url}
	for number := range postings {
		batch.Postings = append(batch.Postings, yagomodel.RWIPosting{
			WordHash: yagomodel.WordHash(url + string(rune('a'+number%words))),
		})
	}

	return batch
}

func liveWordCounts(
	t *testing.T,
	live map[yagomodel.Hash]map[yagomodel.Hash]struct{},
	urls ...string,
) map[string]int {
	t.Helper()
	counts := map[string]int{}
	for _, url := range urls {
		hash, err := yagomodel.HashURL(url)
		if err != nil {
			t.Fatal(err)
		}
		if words, swept := live[hash.Hash()]; swept {
			counts[url] = len(words)
		}
	}

	return counts
}

func TestStalePostingsLeaveWithTheFirstPostingsOfAGroup(t *testing.T) {
	const first, second = "https://example.org/a", "https://example.org/b"
	limit := yagocrawlcontract.MaximumIngestPostings
	for name, test := range map[string]struct {
		batches   []yagocrawlcontract.IngestBatch
		revisions []int
		live      map[string]int
	}{
		"one page": {
			batches:   []yagocrawlcontract.IngestBatch{revisionBatch(first, 2, 3)},
			revisions: []int{3}, live: map[string]int{first: 2},
		},
		"two pages": {
			batches: []yagocrawlcontract.IngestBatch{
				revisionBatch(first, 2, 3), revisionBatch(second, 1, 1),
			},
			revisions: []int{4}, live: map[string]int{first: 2, second: 1},
		},
		"second chunk": {
			batches: []yagocrawlcontract.IngestBatch{
				revisionBatch(first, 2, limit), revisionBatch(second, 1, 1),
			},
			revisions: []int{limit, 1}, live: map[string]int{first: 2, second: 1},
		},
		"a page without postings": {
			batches: []yagocrawlcontract.IngestBatch{
				metaOnlyBatch(first), revisionBatch(second, 1, 1),
			},
			revisions: []int{1}, live: map[string]int{second: 1},
		},
	} {
		t.Run(name, func(t *testing.T) {
			postings, sweeper := &revisionPostingReceiver{}, &transactionSweeper{}
			counter := absorbRevisions(t, postings, sweeper, test.batches...)
			if acks, _ := counter.counts(); acks != len(test.batches) {
				t.Fatalf("acks = %d", acks)
			}
			if !slices.Equal(postings.revisions, test.revisions) {
				t.Fatalf("revisions = %v", postings.revisions)
			}
			if len(sweeper.live) != 1 || sweeper.calls() != 0 {
				t.Fatalf("sweeps = %d, separate = %d", len(sweeper.live), sweeper.calls())
			}
			live := liveWordCounts(t, sweeper.live[0], first, second)
			if !maps.Equal(live, test.live) {
				t.Fatalf("live = %v", live)
			}
		})
	}
}

func TestPagesWithoutPostingsAreNotSwept(t *testing.T) {
	postings, sweeper := &revisionPostingReceiver{}, &transactionSweeper{}
	counter := absorbRevisions(t, postings, sweeper,
		metaOnlyBatch("https://example.org/a"), metaOnlyBatch("https://example.org/b"))
	if acks, _ := counter.counts(); acks != 2 || len(postings.revisions) != 0 ||
		len(sweeper.live) != 0 {
		t.Fatalf("acks = %d, revisions = %v, sweeps = %d",
			acks, postings.revisions, len(sweeper.live))
	}
}

func TestRefusedRevisionRedeliversEveryPage(t *testing.T) {
	for name, test := range map[string]struct {
		receipt rwi.Receipt
		sweep   error
	}{
		"sweep fault": {sweep: errors.New("synthetic sweep failure")},
		"at capacity": {receipt: rwi.Receipt{Busy: true}},
	} {
		for _, pages := range [][]string{
			{"https://example.org/a"},
			{"https://example.org/a", "https://example.org/b"},
		} {
			t.Run(name, func(t *testing.T) {
				postings := &revisionPostingReceiver{}
				postings.receipt = test.receipt
				batches := make([]yagocrawlcontract.IngestBatch, 0, len(pages))
				for _, page := range pages {
					batches = append(batches, postingsBatch(page))
				}
				counter := absorbRevisions(
					t, postings, &transactionSweeper{err: test.sweep}, batches...,
				)
				if acks, naks := counter.counts(); acks != 0 || naks != len(pages) {
					t.Fatalf("acks = %d, naks = %d", acks, naks)
				}
			})
		}
	}
}

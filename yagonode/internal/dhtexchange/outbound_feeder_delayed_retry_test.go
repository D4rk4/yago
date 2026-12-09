package dhtexchange

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/indextransfer"
)

func repeatedPostings(posting yagomodel.RWIPosting, total int) []yagomodel.RWIPosting {
	postings := make([]yagomodel.RWIPosting, total)
	for index := range postings {
		postings[index] = posting
	}

	return postings
}

func freshWordSource(t *testing.T) *wordSourceScript {
	t.Helper()

	word := queueHash(t, "WWWWWWWWWWWW")

	return &wordSourceScript{words: []yagomodel.WordPostings{{
		WordHash: word,
		Postings: []yagomodel.RWIPosting{
			queuePosting(word, yagomodel.WordHash("fresh-a")),
			queuePosting(word, yagomodel.WordHash("fresh-b")),
		},
	}}}
}

func exceptPeer(delayed yagomodel.Hash) OutboundPeerReady {
	return func(peer yagomodel.Hash) bool { return peer != delayed }
}

func TestOutboundFeederRefillsBesideDelayedChunks(t *testing.T) {
	t.Parallel()

	delayed := queueSeed(t, "DDDDDDDDDDDD")
	fresh := queueSeed(t, "AAAAAAAAAAAA")
	held := queuePosting(queueHash(t, "HHHHHHHHHHHH"), yagomodel.WordHash("held"))
	queue := NewOutboundQueue()
	queue.add(delayed, repeatedPostings(held, MaxChunkPostings-5))
	source := freshWordSource(t)

	receipt, err := NewOutboundFeeder(
		queue,
		source,
		&URLSet{},
		func(context.Context) []yagomodel.Seed { return []yagomodel.Seed{fresh} },
		OutboundFeederConfig{Redundancy: 1, MinimumPeerAgeDays: -1},
	).Feed(t.Context(), exceptPeer(delayed.Hash))
	if err != nil {
		t.Fatalf("Feed: %v", err)
	}
	if receipt.State != OutboundFeedEnqueued || source.maxPostings != 5 ||
		queue.Len() != 2 || queue.PostingCount() != MaxChunkPostings-3 ||
		len(queue.chunks[delayed.Hash].Postings) != MaxChunkPostings-5 {
		t.Fatalf(
			"receipt/source/queue = %#v/%d/%d",
			receipt,
			source.maxPostings,
			queue.PostingCount(),
		)
	}
}

func TestOutboundFeederSkipsBesideReadyOrFullChunks(t *testing.T) {
	t.Parallel()

	delayed := queueSeed(t, "DDDDDDDDDDDD")
	fresh := queueSeed(t, "AAAAAAAAAAAA")
	held := queuePosting(queueHash(t, "HHHHHHHHHHHH"), yagomodel.WordHash("held"))
	cases := map[string]func(*OutboundQueue){
		"ready chunk": func(queue *OutboundQueue) {
			queue.add(fresh, []yagomodel.RWIPosting{held})
		},
		"ready chunk beside delayed chunk": func(queue *OutboundQueue) {
			queue.add(fresh, []yagomodel.RWIPosting{held})
			queue.add(delayed, []yagomodel.RWIPosting{held})
		},
		"full delayed chunk": func(queue *OutboundQueue) {
			queue.add(delayed, repeatedPostings(held, MaxChunkPostings))
		},
	}
	for name, prepare := range cases {
		queue := NewOutboundQueue()
		prepare(queue)
		source := freshWordSource(t)

		receipt, err := NewOutboundFeeder(
			queue,
			source,
			&URLSet{},
			func(context.Context) []yagomodel.Seed { return []yagomodel.Seed{fresh} },
			OutboundFeederConfig{Redundancy: 1, MinimumPeerAgeDays: -1},
		).Feed(t.Context(), exceptPeer(delayed.Hash))
		if err != nil || receipt.State != OutboundFeedSkipped || source.selectCalls != 0 {
			t.Fatalf("%s: receipt/error/select = %#v/%v/%d", name, receipt, err, source.selectCalls)
		}
	}
}

func TestOutboundFeederRestoreKeepsDelayedChunks(t *testing.T) {
	t.Parallel()

	delayed := queueSeed(t, "DDDDDDDDDDDD")
	fresh := queueSeed(t, "AAAAAAAAAAAA")
	held := queuePosting(queueHash(t, "HHHHHHHHHHHH"), yagomodel.WordHash("held"))
	missing := yagomodel.WordHash("missing")
	finalizeErr := errors.New("finalize failed")
	source := freshWordSource(t)
	source.words[0].Postings = append(
		source.words[0].Postings,
		queuePosting(source.words[0].WordHash, missing),
	)
	source.finalizeErr = finalizeErr
	selected := slices.Clone(source.words[0].Postings)
	queue := NewOutboundQueue()
	queue.add(delayed, []yagomodel.RWIPosting{held})

	receipt, err := NewOutboundFeeder(
		queue,
		source,
		&URLSet{missing: map[yagomodel.Hash]struct{}{missing: {}}},
		func(context.Context) []yagomodel.Seed { return []yagomodel.Seed{delayed, fresh} },
		OutboundFeederConfig{Redundancy: 2, MinimumPeerAgeDays: -1},
	).Feed(t.Context(), exceptPeer(delayed.Hash))
	if !errors.Is(err, finalizeErr) || receipt.State != OutboundFeedRestored ||
		receipt.Enqueue.TouchedChunks != 2 {
		t.Fatalf("receipt/error = %#v/%v", receipt, err)
	}
	if len(source.restoredWords) != 1 ||
		!slices.EqualFunc(source.restoredWords[0].Postings, selected, samePosting) {
		t.Fatalf("restored words = %#v", source.restoredWords)
	}
	if queue.Len() != 1 || len(queue.chunks[delayed.Hash].Postings) != 1 ||
		!samePosting(queue.chunks[delayed.Hash].Postings[0], held) {
		t.Fatalf("delayed chunk after restore = %#v", queue.chunks)
	}
}

func TestOutboundFeederEnqueueFailureKeepsDelayedChunks(t *testing.T) {
	t.Parallel()

	delayed := queueSeed(t, "DDDDDDDDDDDD")
	held := queuePosting(queueHash(t, "HHHHHHHHHHHH"), yagomodel.WordHash("held"))
	source := freshWordSource(t)
	source.words = append(source.words, yagomodel.WordPostings{
		WordHash: yagomodel.Hash("bad"),
		Postings: []yagomodel.RWIPosting{
			queuePosting(yagomodel.WordHash("word"), yagomodel.WordHash("url")),
		},
	})
	queue := NewOutboundQueue()
	queue.add(delayed, []yagomodel.RWIPosting{held})

	receipt, err := NewOutboundFeeder(
		queue,
		source,
		&URLSet{},
		func(context.Context) []yagomodel.Seed { return []yagomodel.Seed{delayed} },
		OutboundFeederConfig{MaxWords: 2, Redundancy: 1, MinimumPeerAgeDays: -1},
	).Feed(t.Context(), exceptPeer(delayed.Hash))
	if err == nil || receipt.State != OutboundFeedRestored ||
		receipt.Enqueue.TargetCopies != 2 || receipt.RestoredPostings != 3 {
		t.Fatalf("receipt/error = %#v/%v", receipt, err)
	}
	if queue.Len() != 1 || len(queue.chunks[delayed.Hash].Postings) != 1 {
		t.Fatalf("delayed chunk after enqueue failure = %#v", queue.chunks)
	}
}

func samePosting(a, b yagomodel.RWIPosting) bool {
	return a.WordHash == b.WordHash &&
		a.Properties[yagomodel.ColURLHash] == b.Properties[yagomodel.ColURLHash]
}

func TestOutboundSchedulerFeedsBesideDelayedPeers(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 7, 2, 10, 0, 0, 0, time.UTC)
	delayed := queueSeed(t, "DDDDDDDDDDDD")
	fresh := queueSeed(t, "AAAAAAAAAAAA")
	queue := NewOutboundQueue()
	queue.add(delayed, []yagomodel.RWIPosting{
		queuePosting(queueHash(t, "HHHHHHHHHHHH"), yagomodel.WordHash("held")),
	})
	retry := NewOutboundRetryPolicy(OutboundRetryConfig{
		BaseDelay:          time.Minute,
		MaxDelay:           time.Hour,
		QuarantineFailures: 3,
		QuarantineDuration: time.Hour,
		DelayFraction:      func(yagomodel.Hash, int) float64 { return 0.5 },
	})
	retry.Observe(DistributionReceipt{State: DistributionHandoffFailed, Peer: delayed.Hash}, at)
	handoff := &peerHandoffScript{receipts: map[yagomodel.Hash]indextransfer.HandoffReceipt{
		fresh.Hash: acceptedHandoff(indextransfer.HandoffRWIOnly),
	}}
	feeder := NewOutboundFeeder(
		queue,
		freshWordSource(t),
		&URLSet{},
		func(context.Context) []yagomodel.Seed { return []yagomodel.Seed{fresh} },
		OutboundFeederConfig{Redundancy: 1, MinimumPeerAgeDays: -1},
	)
	scheduler := NewOutboundScheduler(
		NewConfirmingOutboundDistributor(queue, handoff, &wordRestorerScript{}, nil),
		retry,
		&observedDistributions{},
		func(context.Context) GateState { return openGateState() },
		OutboundSchedulerConfig{
			Gates: DefaultGateConfig(),
			Feed:  feeder,
			Now:   func() time.Time { return at },
		},
	)

	receipt, err := scheduler.RunOnce(t.Context())
	if err != nil || receipt.Feed.State != OutboundFeedEnqueued ||
		receipt.Distribution.State != DistributionSent ||
		receipt.Distribution.Peer != fresh.Hash ||
		len(handoff.peers) != 1 || queue.Len() != 1 ||
		len(queue.chunks[delayed.Hash].Postings) != 1 {
		t.Fatalf("receipt/error/queue = %#v/%v/%#v", receipt, err, queue.chunks)
	}
}

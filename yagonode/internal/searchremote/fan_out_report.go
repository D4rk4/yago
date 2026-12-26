package searchremote

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/tracectx"
)

const (
	remoteFanOutMessage      = "remote search fan-out completed"
	remotePeerOutcomeMessage = "remote search peer outcome"
)

type peerCallOutcome uint8

const (
	peerAnsweredEmpty peerCallOutcome = iota
	peerAnsweredRows
	peerCallCut
	peerCallTimedOut
	peerCallFailed
)

var peerCallOutcomeNames = [...]string{"empty", "rows", "cut", "timedOut", "failed"}

type askedPeer struct {
	outcome peerCallOutcome
	elapsed time.Duration
}

type fanOutReport struct {
	started          time.Time
	peers            map[yagomodel.Hash]askedPeer
	slowestAnswer    time.Duration
	firstRoundCached bool
}

func newFanOutReport() *fanOutReport {
	return &fanOutReport{started: time.Now(), peers: map[yagomodel.Hash]askedPeer{}}
}

func (s searcher) timedPeerJob(ctx context.Context, job peerSearchJob) peerSearchResult {
	started := time.Now()
	result := s.queryPeerJob(ctx, job)
	result.elapsed = time.Since(started)

	return result
}

func (report *fanOutReport) observe(result peerSearchResult) {
	if report == nil {
		return
	}
	if result.err == nil {
		report.slowestAnswer = max(report.slowestAnswer, result.elapsed)
	}
	peer := report.peers[result.peer.Hash]
	peer.outcome = max(peer.outcome, outcomeOfPeerCall(result))
	peer.elapsed = max(peer.elapsed, result.elapsed)
	report.peers[result.peer.Hash] = peer
}

func outcomeOfPeerCall(result peerSearchResult) peerCallOutcome {
	switch {
	case result.cutByNode || locallyCutRemoteCall(result.err):
		return peerCallCut
	case errors.Is(result.err, context.DeadlineExceeded):
		return peerCallTimedOut
	case result.err != nil:
		return peerCallFailed
	case len(result.response.Resources) > 0:
		return peerAnsweredRows
	default:
		return peerAnsweredEmpty
	}
}

func (report *fanOutReport) write(ctx context.Context, response *searchcore.Response) {
	for _, failure := range response.PartialFailures {
		hash := yagomodel.Hash(failure.Source)
		if peer, asked := report.peers[hash]; asked && peer.outcome < peerCallCut {
			peer.outcome = peerCallFailed
			report.peers[hash] = peer
		}
	}
	var counts [len(peerCallOutcomeNames)]int
	for _, hash := range slices.Sorted(maps.Keys(report.peers)) {
		peer := report.peers[hash]
		counts[peer.outcome]++
		slog.LogAttrs(ctx, slog.LevelDebug, remotePeerOutcomeMessage,
			slog.String("peerHash", hash.String()),
			slog.String("outcome", peerCallOutcomeNames[peer.outcome]),
			slog.Int64("elapsedMilliseconds", peer.elapsed.Milliseconds()),
			tracectx.ServerSpanAttribute(ctx),
		)
	}
	level := slog.LevelDebug
	if counts[peerCallCut]+counts[peerCallTimedOut]+counts[peerCallFailed] > 0 {
		level = slog.LevelWarn
	}
	slog.LogAttrs(ctx, level, remoteFanOutMessage,
		slog.Bool("firstRoundCached", report.firstRoundCached),
		slog.Int("peersAsked", len(report.peers)),
		slog.Int("peersWithRows", counts[peerAnsweredRows]),
		slog.Int("peersEmpty", counts[peerAnsweredEmpty]),
		slog.Int("peersTimedOut", counts[peerCallTimedOut]),
		slog.Int("peersCut", counts[peerCallCut]),
		slog.Int("peersFailed", counts[peerCallFailed]),
		slog.Int64("slowestAnswerMilliseconds", report.slowestAnswer.Milliseconds()),
		slog.Int64("elapsedMilliseconds", time.Since(report.started).Milliseconds()),
		tracectx.ServerSpanAttribute(ctx),
	)
}

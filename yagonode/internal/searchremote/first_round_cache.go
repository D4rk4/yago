package searchremote

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

const (
	firstRoundLifetime   = 5 * time.Minute
	firstRoundEntryLimit = 64
	firstRoundByteLimit  = 16 << 20

	retainedPropertyBytes        = 64
	retainedURLBytes             = 32
	retainedBytesPerEvidenceByte = 4
)

type firstRound struct {
	results    []peerSearchResult
	failures   []searchcore.PartialFailure
	pending    []peerSearchJob
	finishedAt time.Time
	bytes      int
}

type firstRoundCache struct {
	mu     sync.Mutex
	rounds map[string]firstRound
	bytes  int
}

func newFirstRoundCache() *firstRoundCache {
	return &firstRoundCache{rounds: make(map[string]firstRound)}
}

func firstRoundKey(
	req searchcore.Request,
	networkName string,
	evidenceBinding queryMatchEvidenceBinding,
) string {
	request := remoteSearchRequest(req, networkName, 0)
	request.Time = 0
	evidenceBinding.request(&request)

	return strings.Join(
		append(
			[]string{request.Form().Encode(), searchcore.QueryConditionIdentity(req)},
			evidenceBinding.rankingRequirements...),
		"\n",
	)
}

func (cache *firstRoundCache) recall(key string) (firstRound, bool) {
	if cache == nil {
		return firstRound{}, false
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	round, found := cache.rounds[key]
	if !found || time.Since(round.finishedAt) >= firstRoundLifetime {
		return firstRound{}, false
	}

	return round, true
}

func (cache *firstRoundCache) keep(key string, round firstRound) {
	if cache == nil || !slices.ContainsFunc(round.results, answeredWithRows) {
		return
	}
	round.bytes = len(key)
	for _, result := range round.results {
		round.bytes += answerBytes(result)
	}
	for _, job := range round.pending {
		round.bytes += pendingBytes(job)
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	cache.store(key, round)
}

func (cache *firstRoundCache) complete(
	key string,
	asked firstRound,
	answers []peerSearchResult,
) {
	if cache == nil {
		return
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	round := cache.rounds[key]
	if !round.finishedAt.Equal(asked.finishedAt) {
		return
	}
	for _, answer := range answers {
		position := slices.IndexFunc(round.pending, func(job peerSearchJob) bool {
			return peerRankingIdentity(job.peer) == peerRankingIdentity(answer.peer)
		})
		if position < 0 || !answeredWithRows(answer) {
			continue
		}
		round.bytes += answerBytes(answer) - pendingBytes(round.pending[position])
		round.pending = slices.Concat(round.pending[:position], round.pending[position+1:])
		answer.response.IndexAbstract = nil
		round.results = append(slices.Clip(round.results), answer)
	}
	cache.store(key, round)
}

func (cache *firstRoundCache) store(key string, round firstRound) {
	cache.bytes += round.bytes - cache.rounds[key].bytes
	cache.rounds[key] = round
	for len(cache.rounds) > firstRoundEntryLimit || cache.bytes > firstRoundByteLimit {
		cache.dropOldest()
	}
}

func (cache *firstRoundCache) dropOldest() {
	oldest := ""
	for key, round := range cache.rounds {
		if oldest == "" || round.finishedAt.Before(cache.rounds[oldest].finishedAt) {
			oldest = key
		}
	}
	cache.bytes -= cache.rounds[oldest].bytes
	delete(cache.rounds, oldest)
}

func answeredWithRows(result peerSearchResult) bool {
	return len(result.response.Resources) > 0
}

func answerBytes(result peerSearchResult) int {
	evidence, _ := json.Marshal(result.response.ResourceEvidence)
	total := result.peer.RetainedBytes() + len(evidence)*retainedBytesPerEvidenceByte
	for _, row := range result.response.Resources {
		for name, value := range row.Properties {
			total += retainedPropertyBytes + len(name) + len(value)
		}
	}

	return total
}

func pendingBytes(job peerSearchJob) int {
	return job.peer.RetainedBytes() + len(job.request.URLs)*retainedURLBytes
}

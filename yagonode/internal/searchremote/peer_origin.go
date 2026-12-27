package searchremote

import (
	"slices"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func peerIdentityStable(peer yagomodel.Seed) bool {
	if peer.Hash != "" {
		return peer.Hash.Valid()
	}
	_, ok := peer.NetworkAddress()
	return ok
}

func rankingWithPeerIdentity(
	ranking []searchcore.Result,
	identity string,
	peer yagomodel.Seed,
) []searchcore.Result {
	if identity == peerRankingIdentity(peer) && peerIdentityStable(peer) {
		for index := range ranking {
			ranking[index].PeerIdentities = []string{identity}
		}
	}
	return ranking
}

func mergePeerIdentities(existing, incoming []string) []string {
	merged := slices.Clone(existing)
	for _, identity := range incoming {
		if !slices.Contains(merged, identity) {
			merged = append(merged, identity)
		}
	}
	return merged
}

func retainVariantPeerSupport(
	fused []searchcore.Result,
	rankings [][]searchcore.Result,
) []searchcore.Result {
	strongest := make(map[string]searchcore.Result, len(fused))
	identities := make(map[string][]string, len(fused))
	for _, ranking := range rankings {
		for _, row := range ranking {
			key := remoteResultIdentity(row)
			identities[key] = mergePeerIdentities(identities[key], row.PeerIdentities)
			strongest[key] = strongestVariantPeerEvidence(strongest, key, row)
		}
	}
	for index := range fused {
		key := remoteResultIdentity(fused[index])
		row := strongest[key]
		count, support := variantPeerEvidence(row)
		total := count + float64(
			len(identities[key])-len(mergePeerIdentities(nil, row.PeerIdentities)),
		)
		fused[index].Evidence = fused[index].Evidence.With(searchcore.SignalSourceCount, total)
		fused[index].Evidence = fused[index].Evidence.With(
			searchcore.SignalPeerSupport,
			support*total/count,
		)
	}
	return fused
}

func variantPeerEvidence(row searchcore.Result) (float64, float64) {
	count, known := row.Evidence.Value(searchcore.SignalSourceCount)
	if !known {
		count = 1
	}
	support, known := row.Evidence.Value(searchcore.SignalPeerSupport)
	if !known {
		support = 1
	}
	return count, support
}

func strongestVariantPeerEvidence(
	strongest map[string]searchcore.Result,
	key string,
	candidate searchcore.Result,
) searchcore.Result {
	retained, found := strongest[key]
	if !found || strongerVariantPeerEvidence(candidate, retained) {
		return candidate
	}
	return retained
}

func strongerVariantPeerEvidence(candidate, retained searchcore.Result) bool {
	candidateCount, candidateSupport := variantPeerEvidence(candidate)
	retainedCount, retainedSupport := variantPeerEvidence(retained)
	if candidateCount != retainedCount {
		return candidateCount > retainedCount
	}
	if candidateSupport != retainedSupport {
		return candidateSupport > retainedSupport
	}
	return len(mergePeerIdentities(nil, candidate.PeerIdentities)) <
		len(mergePeerIdentities(nil, retained.PeerIdentities))
}

func retainPeerIdentities(
	fused []searchcore.Result,
	rankings [][]searchcore.Result,
) []searchcore.Result {
	identities := make(map[string][]string, len(fused))
	for _, ranking := range rankings {
		for _, row := range ranking {
			key := remoteResultIdentity(row)
			identities[key] = mergePeerIdentities(identities[key], row.PeerIdentities)
		}
	}
	for index := range fused {
		fused[index].PeerIdentities = identities[remoteResultIdentity(fused[index])]
	}
	return fused
}

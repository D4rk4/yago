package searchcore

import "slices"

const (
	ContentOriginPage = "page"
	ContentOriginPeer = "peer"
)

func fuseFederatedOrigins(first, second []Result, firstSeenBounded bool) []Result {
	fused := FuseByReciprocalRank(first, second)
	firstRows := rankedOriginRows(first)
	secondRows := rankedOriginRows(second)
	for index := range fused {
		key := resultIdentity(fused[index])
		localRow, localFound := firstRows[key]
		remoteRow, remoteFound := secondRows[key]
		if !localFound || !remoteFound {
			continue
		}
		if localRow.result.FromPeer() && remoteRow.result.StoredLocally() {
			localRow, remoteRow = remoteRow, localRow
		}
		if !localRow.result.StoredLocally() || !remoteRow.result.FromPeer() {
			continue
		}
		fused[index] = federatedOriginResult(fused[index], localRow, remoteRow, firstSeenBounded)
	}
	sortReciprocalResults(fused)
	return fused
}

func federatedOriginResult(
	fused Result,
	localRow, remoteRow rankedOriginRow,
	firstSeenBounded bool,
) Result {
	origin := localRow.result.Origin
	if origin == ContentOriginPeer && len(localRow.result.PeerIdentities) == 0 {
		origin = ""
	}
	result := selectedFederatedOrigin(
		localRow.result,
		remoteRow.result,
		fused.Evidence,
		origin,
		firstSeenBounded,
	)
	for _, signal := range []RankingSignal{
		SignalLocalRank, SignalRemoteRank, SignalPeerSupport,
		SignalPeerReputation, SignalSourceCount,
	} {
		if value, known := fused.Evidence.Value(signal); known {
			result.Evidence = result.Evidence.With(signal, value)
		}
	}
	result.Score = fused.Score
	if !independentOrigin(origin, localRow.result.PeerIdentities, remoteRow.result.PeerIdentities) {
		result.OverlappingFederatedVotes = true
		result.Score = max(
			ReciprocalRankContribution(localRow.rank),
			ReciprocalRankContribution(remoteRow.rank),
		)
		result.Evidence = result.Evidence.With(SignalSourceCount, 1)
	}
	return result
}

func selectedFederatedOrigin(
	local, remote Result,
	fused RankingEvidence,
	origin string,
	firstSeenBounded bool,
) Result {
	if origin == ContentOriginPeer {
		if !firstSeenBounded {
			return remote
		}
		return local
	}
	evidence := local.Evidence.Overlay(fused)
	for _, signal := range []RankingSignal{
		SignalTermCoverage, SignalGlobalProximity, SignalOrderedProximity, SignalUnorderedProximity,
	} {
		evidence.known &^= uint64(1) << signal
		if value, known := local.Evidence.Value(signal); known {
			evidence = evidence.With(signal, value)
		}
	}
	local.Evidence = evidence
	return local
}

type rankedOriginRow struct {
	result Result
	rank   int
}

func rankedOriginRows(rows []Result) map[string]rankedOriginRow {
	ranked := make(map[string]rankedOriginRow, len(rows))
	for index, row := range rows {
		key := resultIdentity(row)
		if _, found := ranked[key]; !found {
			ranked[key] = rankedOriginRow{result: row, rank: index + 1}
		}
	}
	return ranked
}

func independentOrigin(origin string, suppliers, live []string) bool {
	if origin == ContentOriginPage {
		return true
	}
	if origin != ContentOriginPeer {
		return false
	}
	for _, identity := range suppliers {
		if !slices.Contains(live, identity) {
			return true
		}
	}
	return false
}

package searchremote

import (
	"context"
	"time"
)

func nodeCutPeerCall(search context.Context, err error) bool {
	if err == nil {
		return false
	}
	deadline, bounded := search.Deadline()

	return search.Err() != nil || bounded && !time.Now().Before(deadline)
}

func chargeFailedPeerCall(reputation *reputationSession, result peerSearchResult) {
	if !result.cutByNode {
		recordPeerFailure(reputation, result.peer, result.err)
	}
}

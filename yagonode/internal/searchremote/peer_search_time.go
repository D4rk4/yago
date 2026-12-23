package searchremote

import "time"

const peerSearchNetworkMargin = 200 * time.Millisecond

func peerSearchTimeMilliseconds(perPeerTimeout time.Duration) int {
	allowance := perPeerTimeout - peerSearchNetworkMargin
	if allowance <= 0 {
		allowance = perPeerTimeout
	}

	return int(allowance / time.Millisecond)
}

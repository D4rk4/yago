package dhtexchange

import "github.com/D4rk4/yago/yagomodel"

type outboundQueueExtent map[yagomodel.Hash]int

func (q *OutboundQueue) extent() outboundQueueExtent {
	extent := make(outboundQueueExtent, len(q.chunks))
	for peer, chunk := range q.chunks {
		extent[peer] = len(chunk.Postings)
	}

	return extent
}

func (q *OutboundQueue) rewindTo(extent outboundQueueExtent) {
	for peer, chunk := range q.chunks {
		length, kept := extent[peer]
		if !kept {
			delete(q.chunks, peer)

			continue
		}
		chunk.Postings = chunk.Postings[:length]
	}
}

func (extent outboundQueueExtent) refillCapacity(ready OutboundPeerReady, limit int) int {
	capacity := limit
	for peer, length := range extent {
		if ready == nil || ready(peer) {
			return 0
		}
		capacity = min(capacity, MaxChunkPostings-length)
	}

	return capacity
}

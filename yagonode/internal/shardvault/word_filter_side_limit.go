package shardvault

import (
	"context"
	"log/slog"
	"slices"
)

const wordFilterSaveSkipped = "vault word filter save skipped"

func uncoveredWordFilterSide(filter *wordFilter) []uint64 {
	side := make([]uint64, 0, len(filter.side))
	for key := range filter.side {
		if filter.static == nil || !filter.static.Contains(key) {
			side = append(side, key)
		}
	}
	slices.Sort(side)
	return side
}

func wordFilterFingerprints(filter *wordFilter) uint64 {
	if filter.static == nil {
		return 0
	}
	return uint64(len(filter.static.Fingerprints))
}

func wordFilterSideFits(sideKeys, fingerprints uint64) bool {
	return sideKeys <= fingerprints/8
}

func (e *engine) wordFilterSaveEligible(shard int) bool {
	if e.wordFilterBucket == "" || e.wordFilters[shard].degraded || e.shardFailures[shard] != nil {
		return false
	}
	filter := e.wordFilters[shard]
	sideKeys := uint64(len(uncoveredWordFilterSide(filter)))
	fingerprints := wordFilterFingerprints(filter)
	if wordFilterSideFits(sideKeys, fingerprints) {
		return true
	}
	slog.WarnContext(context.Background(), wordFilterSaveSkipped,
		slog.Int("shard", shard+1),
		slog.Uint64("side_keys", sideKeys),
		slog.Uint64("fingerprints", fingerprints))
	return false
}

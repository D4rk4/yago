package boltvault

import (
	"errors"

	bolt "go.etcd.io/bbolt"
)

var errNoPendingWrites = errors.New("no pending writes")

func holdsPendingWrites(tx *bolt.Tx) bool {
	stats := tx.Stats()

	return stats.GetNodeCount() > 0
}

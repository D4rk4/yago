package boltvault

import (
	"errors"
	"fmt"
	"time"

	bolt "go.etcd.io/bbolt"
)

func MeasureFreePageBytes(path string, lockTimeout time.Duration) (int64, error) {
	if lockTimeout <= 0 {
		return 0, errors.New("measure free page bytes: lock timeout must be positive")
	}
	database, err := bolt.Open(path, compactedFileMode, &bolt.Options{
		ReadOnly:        true,
		PreLoadFreelist: true,
		Timeout:         lockTimeout,
	})
	if err != nil {
		return 0, fmt.Errorf("open free page source: %w", err)
	}
	freeBytes := int64(database.Stats().FreePageN) * int64(database.Info().PageSize)

	return freeBytes, wrapCloseError(database.Close())
}

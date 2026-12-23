package frontiercheckpoint

import (
	"errors"
	"fmt"
	"os"
	"time"

	bolt "go.etcd.io/bbolt"
)

type frontierStateStartupRunner func(string, time.Duration, func() error) error

type frontierStateDatabaseOpener func(
	string,
	os.FileMode,
	*bolt.Options,
) (*bolt.DB, error)

func openFrontierStateDatabase(
	path string,
	maximumBytes uint64,
	maintenance StateMaintenanceAdmission,
) (*bolt.DB, error) {
	return openFrontierStateDatabaseWithStartup(
		path,
		maximumBytes,
		maintenance,
		runWithFrontierStateStartupLease,
		bolt.Open,
	)
}

func openFrontierStateDatabaseWithStartup(
	path string,
	maximumBytes uint64,
	maintenance StateMaintenanceAdmission,
	runStartup frontierStateStartupRunner,
	openDatabase frontierStateDatabaseOpener,
) (*bolt.DB, error) {
	var database *bolt.DB
	err := runStartup(path, databaseLockTimeout, func() error {
		compaction, compactErr := compactFrontierState(path, maximumBytes, maintenance)
		reportFrontierStateCompaction(path, maximumBytes, compaction, compactErr)
		var openErr error
		startedAt := frontierStateOpenClock()
		database, openErr = openDatabase(
			path,
			frontierStateFileMode,
			frontierStateDatabaseOptions(),
		)
		if openErr != nil {
			return fmt.Errorf("open frontier checkpoint database: %w", openErr)
		}
		reportSlowFrontierStateOpen(path, startedAt)

		return nil
	})
	if err == nil {
		return database, nil
	}
	if database != nil {
		err = errors.Join(err, closeFrontierStateDatabase(database))
	}

	return nil, err
}

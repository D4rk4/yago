package frontiercheckpoint

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	bolt "go.etcd.io/bbolt"
)

const msgStateFreePageListNotSaved = "crawler frontier state free page list not saved"

type frontierStateCloseOperations struct {
	saveFreePageList func(*bolt.DB) error
	close            func(*bolt.DB) error
}

func frontierStateDatabaseOptions() *bolt.Options {
	return &bolt.Options{
		Timeout:        databaseLockTimeout,
		NoFreelistSync: true,
		FreelistType:   bolt.FreelistMapType,
	}
}

func closeFrontierStateDatabase(database *bolt.DB) error {
	return closeFrontierStateDatabaseWithOperations(database, frontierStateCloseOperations{
		saveFreePageList: saveFrontierStateFreePageList,
		close:            (*bolt.DB).Close,
	})
}

func closeFrontierStateDatabaseWithOperations(
	database *bolt.DB,
	operations frontierStateCloseOperations,
) error {
	saveErr := operations.saveFreePageList(database)
	if saveErr != nil {
		slog.WarnContext(
			context.Background(),
			msgStateFreePageListNotSaved,
			slog.String("path", database.Path()),
			slog.Any("error", saveErr),
		)
	}

	return errors.Join(saveErr, operations.close(database))
}

func saveFrontierStateFreePageList(database *bolt.DB) error {
	if database.Path() == "" {
		return nil
	}
	if err := database.Update(func(*bolt.Tx) error {
		database.NoFreelistSync = false

		return nil
	}); err != nil {
		return fmt.Errorf("save frontier state free page list: %w", err)
	}

	return nil
}

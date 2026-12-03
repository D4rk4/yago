package shardvault

import (
	"context"
	"fmt"
	"log/slog"

	bolt "go.etcd.io/bbolt"
	boltErrors "go.etcd.io/bbolt/errors"
	"golang.org/x/sys/unix"
)

const (
	quarantineSuffix        = ".quarantine"
	shardQuarantinedMessage = "vault shard quarantined"
)

func openOrQuarantineShard(path string, shard int) (*bolt.DB, error) {
	database, err := openBolt(path, 0o600, openTimeoutOptions())
	if err == nil {
		return database, nil
	}
	if err != boltErrors.ErrChecksum {
		return nil, fmt.Errorf("open shard %d: %w", shard+1, err)
	}
	if renameErr := unix.Renameat2(
		unix.AT_FDCWD,
		path,
		unix.AT_FDCWD,
		path+quarantineSuffix,
		unix.RENAME_NOREPLACE,
	); renameErr != nil {
		return nil, fmt.Errorf("quarantine shard %d: %w", shard+1, renameErr)
	}
	slog.WarnContext(context.Background(), shardQuarantinedMessage,
		slog.Int("shard", shard+1),
		slog.String("path", path),
		slog.Any("error", err),
	)
	database, err = openBolt(path, 0o600, openTimeoutOptions())
	if err != nil {
		return nil, fmt.Errorf("recreate quarantined shard %d: %w", shard+1, err)
	}

	return database, nil
}

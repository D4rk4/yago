package shardvault

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	bolt "go.etcd.io/bbolt"
)

const (
	shardMappingUnit  = int64(1) << 30
	shardMappingLimit = (int64(0xFFFFFFFFFFFF) / shardMappingUnit) * shardMappingUnit
)

type ShardReservationError struct {
	shard     int
	requested int64
	cause     error
}

func (err *ShardReservationError) Error() string {
	return fmt.Sprintf(
		"reserve shard %d mapping of %d bytes: %v",
		err.shard,
		err.requested,
		err.cause,
	)
}

func (err *ShardReservationError) Unwrap() error { return err.cause }

func (err *ShardReservationError) ShardID() int { return err.shard }

func (err *ShardReservationError) RequestedBytes() int64 { return err.requested }

func initialShardMapping(size int64) int64 {
	size = min(size, shardMappingLimit)
	mapping := max(2*size, 4*shardMappingUnit)
	mapping = (mapping + shardMappingUnit - 1) / shardMappingUnit * shardMappingUnit

	return min(mapping, shardMappingLimit)
}

func openReservedShard(path string, shard int) (*bolt.DB, error) {
	var size int64
	info, err := os.Stat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("stat shard %d at %s: %w", shard, path, err)
	}
	if err == nil {
		size = info.Size()
	}
	return openShardMapping(path, shard, initialShardMapping(size))
}

func openShardMapping(path string, shard int, mapping int64) (*bolt.DB, error) {
	options := openTimeoutOptions()
	options.InitialMmapSize = int(mapping)
	options.MaxSize = int(mapping)
	database, err := openBolt(path, 0o600, options)
	if errors.Is(err, syscall.ENOMEM) {
		return nil, &ShardReservationError{shard: shard, requested: mapping, cause: err}
	}
	return database, err
}

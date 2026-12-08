package shardvault

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/cespare/xxhash/v2"
	bolt "go.etcd.io/bbolt"
	"golang.org/x/sys/unix"
)

const (
	wordFilterFileSuffix       = ".word-filter"
	wordFilterSaveFailure      = "vault word filter save failed"
	wordFilterRestoreFailure   = "vault word filter restore failed"
	wordFilterRestoreCompleted = "vault word filter restore completed"
)

var (
	writeWordFilterFile  = writeWordFilterSidecar
	removeWordFilterFile = os.Remove
)

func (e *engine) saveWordFilter(shard int, database *bolt.DB) {
	if e.wordFilterBucket == "" || e.wordFilters[shard].degraded || e.shardFailures[shard] != nil {
		return
	}
	path := shardPath(e.dir, shard)
	err := saveWordFilterGeneration(database)
	if err == nil {
		var identity wordFilterIdentity
		identity, err = e.wordFilterIdentity(path, database)
		if err == nil {
			err = writeWordFilterFile(
				path+wordFilterFileSuffix,
				encodeWordFilterFile(identity, e.wordFilters[shard]),
				0o600,
			)
		}
	}
	if err != nil {
		_ = removeWordFilterFile(path + wordFilterFileSuffix)
		slog.WarnContext(context.Background(), wordFilterSaveFailure,
			slog.Int("shard", shard+1), slog.Any("error", err))
	}
}

type WordFilterConsumptionError struct {
	Shard int
	Path  string
	Cause error
}

func (err *WordFilterConsumptionError) Error() string {
	return fmt.Sprintf("consume shard %d word filter %s: %v", err.Shard, err.Path, err.Cause)
}

func (err *WordFilterConsumptionError) Unwrap() error { return err.Cause }

func (e *engine) restoreWordFilter(shard int, progress startupProgress) (*wordFilter, error) {
	path := shardPath(e.dir, shard)
	file := path + wordFilterFileSuffix
	current, identityErr := e.wordFilterIdentity(path, e.shards[shard])
	var filter *wordFilter
	var readErr error
	if identityErr == nil {
		filter, readErr = readWordFilterFile(file, current)
	}
	if err := consumeWordFilterGeneration(e.shards[shard]); err != nil {
		progress.logger.WarnContext(context.Background(), wordFilterRestoreFailure,
			slog.Int("shard", shard+1), slog.Any("error", err))
		return nil, &WordFilterConsumptionError{Shard: shard + 1, Path: file, Cause: err}
	}
	if err := removeWordFilterFile(file); err != nil && !errors.Is(err, os.ErrNotExist) {
		progress.logger.WarnContext(context.Background(), wordFilterRestoreFailure,
			slog.Int("shard", shard+1), slog.Any("error", err))
	}
	if identityErr != nil {
		progress.logger.WarnContext(context.Background(), wordFilterRestoreFailure,
			slog.Int("shard", shard+1), slog.Any("error", identityErr))
		return nil, nil
	}
	if readErr != nil {
		if !errors.Is(readErr, os.ErrNotExist) && !errors.Is(readErr, errWordFilterIdentity) {
			progress.logger.WarnContext(context.Background(), wordFilterRestoreFailure,
				slog.Int("shard", shard+1), slog.Any("error", readErr))
		}
		return nil, nil
	}
	return filter, nil
}

func (e *engine) wordFilterIdentity(path string, database *bolt.DB) (wordFilterIdentity, error) {
	if e.wordFilterWidth < 0 {
		return wordFilterIdentity{}, errors.New("invalid word filter width")
	}
	var status unix.Stat_t
	if err := unix.Stat(path, &status); err != nil {
		return wordFilterIdentity{}, fmt.Errorf("stat shard: %w", err)
	}
	identity := wordFilterIdentity{
		bucket:   xxhash.Sum64String(string(e.wordFilterBucket)),
		width:    uint64(e.wordFilterWidth),
		device:   status.Dev,
		inode:    status.Ino,
		modified: status.Mtim.Nano(),
	}
	if err := database.View(func(tx *bolt.Tx) error {
		var err error
		identity.transaction, err = wordFilterTransaction(tx.ID())
		if bucket := tx.Bucket([]byte(wordFilterGenerationBucket)); bucket != nil {
			generation := bucket.Get([]byte(wordFilterGenerationKey))
			if len(generation) == len(identity.generation) {
				copy(identity.generation[:], generation)
				identity.hasGeneration = true
			}
		}
		return err
	}); err != nil {
		return wordFilterIdentity{}, fmt.Errorf("read shard transaction: %w", err)
	}
	return identity, nil
}

func wordFilterTransaction(transaction int) (uint64, error) {
	if transaction < 0 {
		return 0, errors.New("invalid shard transaction")
	}
	return uint64(transaction), nil
}

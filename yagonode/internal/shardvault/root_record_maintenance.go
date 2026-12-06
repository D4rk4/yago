package shardvault

import (
	"context"
	"fmt"
	"log/slog"

	bolt "go.etcd.io/bbolt"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type ReservedBucketNameError struct {
	Name vault.Name
}

func (err *ReservedBucketNameError) Error() string {
	return fmt.Sprintf("bucket name %s is reserved", err.Name)
}

func (e *engine) recoverBeforeMaintenance(ctx context.Context) error {
	if err := acquireGlobalRead(ctx, &e.lifecycle); err != nil {
		return err
	}
	needed, err := e.hasRootRecordRecoveryWork(ctx)
	e.lifecycle.RUnlock()
	if err != nil || !needed {
		return err
	}
	if err := e.acquireRecoveryExclusion(ctx); err != nil {
		return err
	}
	defer e.lifecycle.Unlock()
	return recoverCompactionRootRecords(e, ctx, slog.Default())
}

func (e *engine) hasRootRecordRecoveryWork(ctx context.Context) (bool, error) {
	for index := range e.shardCount() {
		var needed bool
		err := e.withShard(ctx, index, func(database *bolt.DB) error {
			return database.View(func(tx *bolt.Tx) error {
				if len(rootRecords(tx)) > 0 {
					needed = true
					return nil
				}
				bucket := tx.Bucket([]byte(rootRecordQuarantineBucket))
				if bucket != nil {
					key, _ := bucket.Cursor().First()
					needed = key != nil
				}
				return nil
			})
		})
		if err != nil {
			return false, fmt.Errorf("inspect shard %d root records: %w", index+1, err)
		}
		if needed {
			return true, nil
		}
	}
	return false, nil
}

func (e *engine) acquireRecoveryExclusion(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("acquire recovery exclusion: %w", err)
	}
	acquired := make(chan struct{})
	go func() {
		e.lifecycle.Lock()
		select {
		case acquired <- struct{}{}:
		case <-ctx.Done():
			e.lifecycle.Unlock()
		}
	}()
	select {
	case <-acquired:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("acquire recovery exclusion: %w", ctx.Err())
	}
}

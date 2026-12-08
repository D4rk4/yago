package shardvault

import (
	"context"
	"fmt"

	bolt "go.etcd.io/bbolt"
)

type shardRecordSelection struct {
	keeps       func(bucket, key []byte) bool
	fillPercent float64
}

func copyShardRecords(
	ctx context.Context,
	src, dst *bolt.DB,
	selection shardRecordSelection,
) error {
	copier, err := newShardRecordCopier(dst, selection.fillPercent)
	if err != nil {
		return err
	}
	err = src.View(func(tx *bolt.Tx) error {
		return tx.ForEach(func(name []byte, sb *bolt.Bucket) error {
			if sb == nil {
				return fmt.Errorf("%w: key %x", errStructuralRootRecord, name)
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				return fmt.Errorf("context: %w", ctxErr)
			}
			if startErr := copier.startBucket(name); startErr != nil {
				return startErr
			}

			return copyBucketRecords(ctx, copier, name, sb, selection.keeps)
		})
	})
	if err != nil {
		copier.abort()

		return fmt.Errorf("copy shard records: %w", err)
	}

	return copier.commit()
}

func copyBucketRecords(
	ctx context.Context,
	copier *shardRecordCopier,
	name []byte,
	bucket *bolt.Bucket,
	keeps func(bucket, key []byte) bool,
) error {
	if err := bucket.ForEach(func(k, v []byte) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("context: %w", ctxErr)
		}
		if !keeps(name, k) {
			return nil
		}

		return copier.put(k, v)
	}); err != nil {
		return fmt.Errorf("copy bucket records: %w", err)
	}

	return nil
}

type shardRecordCopier struct {
	dst         *bolt.DB
	tx          *bolt.Tx
	bucket      *bolt.Bucket
	name        []byte
	pending     int64
	fillPercent float64
}

func newShardRecordCopier(dst *bolt.DB, fillPercent float64) (*shardRecordCopier, error) {
	tx, err := dst.Begin(true)
	if err != nil {
		return nil, fmt.Errorf("begin shard copy write: %w", err)
	}

	return &shardRecordCopier{dst: dst, tx: tx, fillPercent: fillPercent}, nil
}

func (c *shardRecordCopier) startBucket(name []byte) error {
	bucket, err := createBucketIfNotExists(c.tx, name)
	if err != nil {
		return fmt.Errorf("create shard copy bucket: %w", err)
	}
	bucket.FillPercent = c.fillPercent
	c.bucket = bucket
	c.name = append(c.name[:0], name...)

	return nil
}

func (c *shardRecordCopier) put(key, value []byte) error {
	if err := c.bucket.Put(key, value); err != nil {
		return fmt.Errorf("shard copy put: %w", err)
	}
	c.pending += int64(len(key) + len(value))
	if c.pending < splitTxMaxBytes {
		return nil
	}
	name := append([]byte{}, c.name...)
	if err := commitTx(c.tx); err != nil {
		return fmt.Errorf("commit shard copy batch: %w", err)
	}
	c.pending = 0
	tx, err := c.dst.Begin(true)
	if err != nil {
		return fmt.Errorf("begin shard copy write: %w", err)
	}
	c.tx = tx

	return c.startBucket(name)
}

func (c *shardRecordCopier) commit() error {
	if err := commitTx(c.tx); err != nil {
		return fmt.Errorf("commit shard copy: %w", err)
	}
	c.tx = nil

	return nil
}

func (c *shardRecordCopier) abort() {
	if c.tx != nil {
		_ = c.tx.Rollback()
	}
}

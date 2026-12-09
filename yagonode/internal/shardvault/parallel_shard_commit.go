package shardvault

import (
	"sync"

	bolt "go.etcd.io/bbolt"
)

type shardCommitResult struct {
	written   bool
	highWater int64
	reserve   int64
	err       error
}

func startingShardCommit(tx *bolt.Tx) shardCommitResult {
	return shardCommitResult{written: true, highWater: tx.Size(), reserve: int64(tx.DB().MaxSize)}
}

func commitShardTransactions(transactions []*bolt.Tx) []shardCommitResult {
	results := make([]shardCommitResult, len(transactions))
	var written []int
	for index, tx := range transactions {
		if tx == nil {
			continue
		}
		if !holdsPendingWrites(tx) {
			_ = tx.Rollback()

			continue
		}
		results[index] = startingShardCommit(tx)
		written = append(written, index)
	}
	if len(written) == 1 {
		index := written[0]
		results[index].err = commitShardTransaction(transactions[index])
		return results
	}
	var commits sync.WaitGroup
	for _, index := range written {
		commits.Go(func() {
			results[index].err = commitShardTransaction(transactions[index])
		})
	}
	commits.Wait()
	return results
}

func commitShardTransaction(tx *bolt.Tx) error {
	if err := commitTx(tx); err != nil {
		_ = tx.Rollback()

		return err
	}

	return nil
}

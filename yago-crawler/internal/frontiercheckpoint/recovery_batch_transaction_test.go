package frontiercheckpoint

import (
	"errors"
	"testing"

	bolt "go.etcd.io/bbolt"
)

func TestRecoveryPageBatchWritesOnlyForRetiredPages(t *testing.T) {
	checkpoint, provenance, page := admittedCheckpoint(t)
	generation := recoveryCheckpointGeneration(t, checkpoint)
	batch, err := checkpoint.LoadRecoveryPageBatch(testContext, provenance, 0, 1, 1)
	if err != nil || len(batch.Pages) != 1 || batch.Pages[0].URL != page.URL ||
		batch.RetiredPages != 0 {
		t.Fatalf("live recovery batch = %+v, %v", batch, err)
	}
	if got := recoveryCheckpointGeneration(t, checkpoint); got != generation {
		t.Fatalf("live recovery generation = %d, want %d", got, generation)
	}
	prefix, err := provenancePrefix(provenance)
	if err != nil {
		t.Fatal(err)
	}
	mutateCheckpoint(t, checkpoint, func(tx *bolt.Tx) error {
		host, err := readHostRecord(tx.Bucket(hostsBucket), prefix, page.Host)
		if err != nil {
			return err
		}
		host.Retired = true
		return writeHostRecord(tx.Bucket(hostsBucket), prefix, page.Host, host)
	})
	generation = recoveryCheckpointGeneration(t, checkpoint)
	batch, err = checkpoint.LoadRecoveryPageBatch(testContext, provenance, 0, 1, 1)
	if err != nil || len(batch.Pages) != 0 || batch.RetiredPages != 1 || !batch.Complete {
		t.Fatalf("retired recovery batch = %+v, %v", batch, err)
	}
	if got := recoveryCheckpointGeneration(t, checkpoint); got != generation+1 {
		t.Fatalf("retired recovery generation = %d, want %d", got, generation+1)
	}
	batch, err = checkpoint.LoadRecoveryPageBatch(testContext, provenance, 0, 1, 1)
	if err != nil || len(batch.Pages) != 0 || batch.RetiredPages != 0 || !batch.Complete {
		t.Fatalf("persisted recovery batch = %+v, %v", batch, err)
	}
	if got := recoveryCheckpointGeneration(t, checkpoint); got != generation+1 {
		t.Fatalf("empty recovery generation = %d, want %d", got, generation+1)
	}
}

func TestRecoveryPageBatchRejectsRetiredPendingUnderflow(t *testing.T) {
	checkpoint, provenance, page := admittedCheckpoint(t)
	retireCheckpointTestHost(t, checkpoint, provenance, page.Host)
	mutateRunRecord(t, checkpoint, provenance, func(record *runRecord) { record.Pending = 0 })
	generation := recoveryCheckpointGeneration(t, checkpoint)
	if _, err := checkpoint.LoadRecoveryPageBatch(
		testContext,
		provenance,
		0,
		1,
		1,
	); !errors.Is(err, ErrCorruptCheckpoint) {
		t.Fatalf("retired recovery batch underflow error = %v", err)
	}
	if got := recoveryCheckpointGeneration(t, checkpoint); got != generation {
		t.Fatalf("rejected recovery batch generation = %d, want %d", got, generation)
	}
}

func recoveryCheckpointGeneration(t *testing.T, checkpoint *FrontierCheckpoint) int {
	t.Helper()
	var generation int
	if err := checkpoint.database.View(func(tx *bolt.Tx) error {
		generation = tx.ID()
		return nil
	}); err != nil {
		t.Fatalf("read checkpoint generation: %v", err)
	}
	return generation
}

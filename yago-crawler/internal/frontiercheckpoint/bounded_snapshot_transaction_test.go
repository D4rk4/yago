package frontiercheckpoint

import (
	"errors"
	"testing"

	bolt "go.etcd.io/bbolt"
	bolterrors "go.etcd.io/bbolt/errors"
)

func TestBoundedLoadWithoutRetiredPagesCommitsNoTransaction(t *testing.T) {
	checkpoint, provenance, page := admittedCheckpoint(t)
	generation := recoveryCheckpointGeneration(t, checkpoint)
	snapshot, err := checkpoint.LoadBounded(testContext, provenance, 1)
	if err != nil || len(snapshot.Outstanding) != 1 || snapshot.Outstanding[0].URL != page.URL ||
		snapshot.Counters.Pending != 1 || !snapshot.RecoveryComplete {
		t.Fatalf("live bounded load = %+v, %v", snapshot, err)
	}
	if got := recoveryCheckpointGeneration(t, checkpoint); got != generation {
		t.Fatalf("live bounded load generation = %d, want %d", got, generation)
	}
}

func TestBoundedLoadWithRetiredPagesCommitsCompletion(t *testing.T) {
	checkpoint, provenance, page := admittedCheckpoint(t)
	if err := checkpoint.FinishSeeding(testContext, provenance, testRunTally()); err != nil {
		t.Fatalf("finish retired bounded load seeding: %v", err)
	}
	retireCheckpointTestHost(t, checkpoint, provenance, page.Host)
	generation := recoveryCheckpointGeneration(t, checkpoint)
	snapshot, err := checkpoint.LoadBounded(testContext, provenance, 1)
	if err != nil || len(snapshot.Outstanding) != 0 || snapshot.Counters.Pending != 0 ||
		!snapshot.Completed || !snapshot.RecoveryComplete {
		t.Fatalf("retired bounded load = %+v, %v", snapshot, err)
	}
	if got := recoveryCheckpointGeneration(t, checkpoint); got != generation+1 {
		t.Fatalf("retired bounded load generation = %d, want %d", got, generation+1)
	}
	state, err := checkpoint.Inspect(testContext, provenance, []byte("corrupt-identity"))
	if err != nil || state.Status != RunCompleted || state.Pending != 0 {
		t.Fatalf("retired bounded load state = %+v, %v", state, err)
	}
	if _, err := checkpoint.LoadBounded(testContext, provenance, 1); err != nil {
		t.Fatalf("reload retired bounded state: %v", err)
	}
	if got := recoveryCheckpointGeneration(t, checkpoint); got != generation+1 {
		t.Fatalf("settled bounded load generation = %d, want %d", got, generation+1)
	}
}

func TestBoundedLoadReportsRetiredPageWriteFailure(t *testing.T) {
	checkpoint, provenance, page := admittedCheckpoint(t)
	retireCheckpointTestHost(t, checkpoint, provenance, page.Host)
	path := checkpoint.database.Path()
	if err := checkpoint.Close(); err != nil {
		t.Fatalf("close retired bounded load fixture: %v", err)
	}
	database, err := bolt.Open(path, 0o600, &bolt.Options{ReadOnly: true})
	if err != nil {
		t.Fatalf("open read-only bounded load fixture: %v", err)
	}
	readOnly := &FrontierCheckpoint{database: database}
	t.Cleanup(func() { _ = readOnly.Close() })
	if _, err := readOnly.LoadBounded(
		testContext,
		provenance,
		1,
	); !errors.Is(err, bolterrors.ErrDatabaseReadOnly) {
		t.Fatalf("retired bounded load write error = %v", err)
	}
}

func retireCheckpointTestHost(
	t *testing.T,
	checkpoint *FrontierCheckpoint,
	provenance []byte,
	host string,
) {
	t.Helper()
	prefix, err := provenancePrefix(provenance)
	if err != nil {
		t.Fatal(err)
	}
	mutateCheckpoint(t, checkpoint, func(transaction *bolt.Tx) error {
		record, err := readHostRecord(transaction.Bucket(hostsBucket), prefix, host)
		if err != nil {
			return err
		}
		record.Retired = true
		return writeHostRecord(transaction.Bucket(hostsBucket), prefix, host, record)
	})
}

package frontiercheckpoint

import (
	"encoding/binary"
	"testing"

	bolt "go.etcd.io/bbolt"
)

func commitUntilClosed(database *bolt.DB, committed chan<- struct{}) uint64 {
	for sequence := uint64(0); ; sequence++ {
		if err := database.Update(func(transaction *bolt.Tx) error {
			return transaction.Bucket(runsBucket).SetSequence(sequence + 1)
		}); err != nil {
			return sequence
		}
		if sequence == 0 {
			close(committed)
		}
	}
}

func TestCloseDuringCommitsSavesTheFreePageListAndKeepsEveryCommit(t *testing.T) {
	for range 20 {
		path := testCheckpointPath(t)
		checkpoint := openTestCheckpoint(t, path)
		committed := make(chan struct{})
		acknowledged := make(chan []byte)
		go func() {
			count := commitUntilClosed(checkpoint.database, committed)
			acknowledged <- binary.BigEndian.AppendUint64(nil, count)
		}()
		<-committed
		if err := checkpoint.Close(); err != nil {
			t.Fatalf("close during commits: %v", err)
		}
		want := binary.BigEndian.Uint64(<-acknowledged)
		if freePageListPage(t, path) == noFreePageList {
			t.Fatal("closed frontier state has no saved free page list")
		}
		var kept uint64
		if err := openTestCheckpoint(t, path).database.View(func(transaction *bolt.Tx) error {
			kept = transaction.Bucket(runsBucket).Sequence()

			return nil
		}); err != nil {
			t.Fatalf("read kept commits: %v", err)
		}
		if kept != want {
			t.Fatalf("kept commits = %d, want %d", kept, want)
		}
	}
}

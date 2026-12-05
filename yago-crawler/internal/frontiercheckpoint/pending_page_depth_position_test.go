package frontiercheckpoint

import (
	"bytes"
	"errors"
	"fmt"
	"testing"

	bolt "go.etcd.io/bbolt"
)

func TestPendingDepthPropagatesPageRemovalFailure(t *testing.T) {
	checkpoint, provenance, _ := depthScanFixture(t, 0, 1)
	prefix, err := provenancePrefix(provenance)
	if err != nil {
		t.Fatal(err)
	}
	discard := pendingPageDepthDiscard{provenance: provenance, prefix: prefix, maximumDepth: 1}
	if err := checkpoint.readTransaction(testContext, func(transaction *bolt.Tx) error {
		cause := transaction.Bucket(pagesBucket).Delete(sequenceRowKey(prefix, 1))
		if cause == nil {
			t.Fatal("read-only page deletion succeeded")
		}
		if err := discard.apply(transaction); !errors.Is(err, cause) {
			t.Fatalf("read-only depth discard error = %v, want %v", err, cause)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if removed, err := checkpoint.DiscardPendingPagesBeyondDepth(
		testContext,
		provenance,
		1,
	); err != nil ||
		removed != 1 {
		t.Fatalf("writable depth discard = %d, %v", removed, err)
	}
}

func TestPendingDepthRejectsDuplicatePositionAcrossBatches(t *testing.T) {
	checkpoint, provenance, pages := depthScanFixture(t, 256, 257)
	prefix, err := provenancePrefix(provenance)
	if err != nil {
		t.Fatal(err)
	}
	deep := pages[256]
	shallow := deep
	shallow.Depth = 0
	deepEncoded, err := encodeRow("page", deep)
	if err != nil {
		t.Fatal(err)
	}
	shallowEncoded, err := encodeRow("page", shallow)
	if err != nil {
		t.Fatal(err)
	}
	mutateCheckpoint(t, checkpoint, func(transaction *bolt.Tx) error {
		if err := transaction.Bucket(pagesBucket).
			Put(sequenceRowKey(prefix, 513), shallowEncoded); err != nil {
			return fmt.Errorf("put duplicate page: %w", err)
		}
		if err := transaction.Bucket(pagePositionsBucket).
			Put(childRowKey(prefix, deep.URL), sequenceValue(513)); err != nil {
			return fmt.Errorf("put page position: %w", err)
		}
		return nil
	})
	generation := recoveryCheckpointGeneration(t, checkpoint)
	removed, err := checkpoint.DiscardPendingPagesBeyondDepth(testContext, provenance, 1)
	if !errors.Is(err, ErrCorruptCheckpoint) || removed != 0 {
		t.Fatalf("corrupt position discard = %d, %v", removed, err)
	}
	if got := recoveryCheckpointGeneration(t, checkpoint); got != generation {
		t.Fatalf("corrupt position committed generation %d, want %d", got, generation)
	}
	if err := checkpoint.readTransaction(testContext, func(transaction *bolt.Tx) error {
		bucket := transaction.Bucket(pagesBucket)
		if !bytes.Equal(bucket.Get(sequenceRowKey(prefix, 257)), deepEncoded) ||
			!bytes.Equal(bucket.Get(sequenceRowKey(prefix, 513)), shallowEncoded) {
			t.Fatal("corrupt position changed a page")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

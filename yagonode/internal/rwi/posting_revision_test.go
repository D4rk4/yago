package rwi

import (
	"errors"
	"fmt"
	"testing"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func storedRevision(t *testing.T, words ...string) (harness, PostingRevisionReceiver) {
	t.Helper()
	h := openHarness(t, 0, 100)
	entries := make([]yagomodel.RWIPosting, 0, len(words))
	for _, word := range words {
		entries = append(entries, posting(word, "page"))
	}
	if _, err := h.rwi.Receiver.Receive(t.Context(), entries); err != nil {
		t.Fatal(err)
	}

	return h, h.rwi.Receiver.(PostingRevisionReceiver)
}

func requirePostings(t *testing.T, h harness, present map[string]bool) {
	t.Helper()
	for word, want := range present {
		count, err := h.rwi.Index.RWIURLCount(t.Context(), yagomodel.WordHash(word))
		if err != nil || (count == 1) != want {
			t.Fatalf("postings of %q = %d, %v, want present %v", word, count, err, want)
		}
	}
}

func TestRevisionDropsStalePostingsBeforeItStoresTheNewOnes(t *testing.T) {
	h, receiver := storedRevision(t, "stale", "kept")
	drop := func(tx *vault.Txn) error {
		for _, word := range []string{"stale", "kept"} {
			if _, err := h.rwi.Purger.PurgePosting(
				tx, yagomodel.WordHash(word), yagomodel.WordHash("page"),
			); err != nil {
				return fmt.Errorf("purge posting: %w", err)
			}
		}

		return nil
	}
	receipt, err := receiver.ReceiveRevision(
		t.Context(), []yagomodel.RWIPosting{posting("kept", "page"), posting("new", "page")}, drop,
	)
	if err != nil || receipt.Busy {
		t.Fatalf("receipt = %+v, error = %v", receipt, err)
	}
	requirePostings(t, h, map[string]bool{"stale": false, "kept": true, "new": true})
}

func TestFailedRevisionKeepsTheStoredPostings(t *testing.T) {
	failure := errors.New("synthetic purge failure")
	for name, test := range map[string]struct {
		failure error
		busy    bool
	}{
		"storage fault": {failure: failure},
		"at capacity":   {failure: vault.ErrAtCapacity, busy: true},
	} {
		t.Run(name, func(t *testing.T) {
			h, receiver := storedRevision(t, "stale")
			receipt, err := receiver.ReceiveRevision(
				t.Context(), []yagomodel.RWIPosting{posting("new", "page")},
				func(tx *vault.Txn) error {
					if _, err := h.rwi.Purger.PurgePosting(
						tx, yagomodel.WordHash("stale"), yagomodel.WordHash("page"),
					); err != nil {
						return fmt.Errorf("purge posting: %w", err)
					}

					return test.failure
				},
			)
			if receipt.Busy != test.busy || (err == nil) != test.busy ||
				(!test.busy && !errors.Is(err, failure)) {
				t.Fatalf("receipt = %+v, error = %v", receipt, err)
			}
			requirePostings(t, h, map[string]bool{"stale": true, "new": false})
		})
	}
}

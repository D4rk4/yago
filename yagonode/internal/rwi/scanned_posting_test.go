package rwi

import (
	"context"
	"errors"
	"maps"
	"testing"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type decodingOnlyIndex struct{ PostingIndex }

func positionedPosting(word, urlSeed string) yagomodel.RWIPosting {
	entry := posting(word, urlSeed)
	entry.Properties[yagomodel.ColTextPosition] = "7"

	return entry
}

func TestScanWordBorrowedLendsTheSamePostingsAsScanWord(t *testing.T) {
	h := openHarness(t, 0, 100)
	if _, err := h.rwi.Receiver.Receive(t.Context(), []yagomodel.RWIPosting{
		positionedPosting("w1", "u1"),
		positionedPosting("w1", "u2"),
		positionedPosting("w2", "u3"),
	}); err != nil {
		t.Fatalf("Intake: %v", err)
	}
	word := yagomodel.WordHash("w1")
	var scanned []yagomodel.RWIPosting
	if err := h.rwi.Index.ScanWord(
		t.Context(),
		word,
		func(entry yagomodel.RWIPosting) (bool, error) {
			scanned = append(scanned, entry)

			return true, nil
		},
	); err != nil {
		t.Fatalf("ScanWord: %v", err)
	}

	var lent []yagomodel.RWIPosting
	err := LendPostings(h.rwi.Index).ScanWordBorrowed(
		t.Context(),
		word,
		func(row ScannedPosting) (bool, error) {
			appearance, typed := row.Appearance()
			entry, err := row.Decode()
			if !typed || string(appearance.URLHash) != entry.Properties[yagomodel.ColURLHash] {
				t.Fatalf("appearance = %+v, %t for %v", appearance, typed, entry.Properties)
			}
			lent = append(lent, entry)

			return true, err
		},
	)
	if err != nil {
		t.Fatalf("ScanWordBorrowed: %v", err)
	}
	if len(lent) != 2 || len(scanned) != 2 {
		t.Fatalf("lent %d postings, scanned %d, want 2 and 2", len(lent), len(scanned))
	}
	for position, entry := range lent {
		if entry.WordHash != scanned[position].WordHash ||
			!maps.Equal(entry.Properties, scanned[position].Properties) {
			t.Fatalf("lent = %v, scanned = %v", entry, scanned[position])
		}
	}
}

func TestScanWordBorrowedRefusesACorruptRowLikeScanWord(t *testing.T) {
	_, index, _, _, engine := openScriptedRWI(t, fakeURLDirectory{})
	word := yagomodel.WordHash("w1")
	key := postingKey(word, yagomodel.WordHash("u1"))
	engine.buckets[PostingsBucket][string(key)] = storedPostingWithOversizedColumn()

	scanned := index.ScanWord(t.Context(), word, func(yagomodel.RWIPosting) (bool, error) {
		return true, nil
	})
	borrowed := LendPostings(index).ScanWordBorrowed(
		t.Context(),
		word,
		func(row ScannedPosting) (bool, error) {
			if appearance, typed := row.Appearance(); typed {
				t.Fatalf("appearance = %+v from a corrupt row", appearance)
			}
			_, err := row.Decode()

			return true, err
		},
	)
	if !errors.Is(borrowed, vault.ErrCorruptValue) ||
		!errors.Is(borrowed, yagomodel.ErrBadRWIPosting) {
		t.Fatalf("borrowed scan error = %v", borrowed)
	}
	if !errors.Is(scanned, vault.ErrCorruptValue) {
		t.Fatalf("scan error = %v", scanned)
	}
}

func TestScanWordBorrowedStopsOnACanceledContext(t *testing.T) {
	h := openHarness(t, 0, 100)
	if _, err := h.rwi.Receiver.Receive(t.Context(), []yagomodel.RWIPosting{
		posting("w1", "u1"),
		posting("w1", "u2"),
	}); err != nil {
		t.Fatalf("Intake: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	visited := 0
	err := LendPostings(h.rwi.Index).ScanWordBorrowed(
		ctx,
		yagomodel.WordHash("w1"),
		func(ScannedPosting) (bool, error) {
			visited++
			cancel()

			return true, nil
		},
	)
	if !errors.Is(err, context.Canceled) || visited != 1 {
		t.Fatalf("visited = %d, error = %v, want one visit and context canceled", visited, err)
	}
}

func TestLendPostingsLendsDecodedPostingsFromAPlainIndex(t *testing.T) {
	h := openHarness(t, 0, 100)
	if _, err := h.rwi.Receiver.Receive(t.Context(), []yagomodel.RWIPosting{
		posting("w1", "u1"),
	}); err != nil {
		t.Fatalf("Intake: %v", err)
	}
	word := yagomodel.WordHash("w1")
	var lent []yagomodel.RWIPosting
	err := LendPostings(decodingOnlyIndex{h.rwi.Index}).ScanWordBorrowed(
		t.Context(),
		word,
		func(row ScannedPosting) (bool, error) {
			if appearance, typed := row.Appearance(); typed {
				t.Fatalf("appearance = %+v without stored bytes", appearance)
			}
			entry, err := row.Decode()
			lent = append(lent, entry)

			return true, err
		},
	)
	if err != nil || len(lent) != 1 || lent[0].WordHash != word ||
		lent[0].Properties[yagomodel.ColURLHash] != yagomodel.WordHash("u1").String() {
		t.Fatalf("lent = %v, %v", lent, err)
	}
}

func TestLendPostingsReportsAFailedPlainScan(t *testing.T) {
	_, index, _, _, engine := openScriptedRWI(t, fakeURLDirectory{})
	failure := errors.New("scan failed")
	engine.scanErrors[PostingsBucket] = failure
	for name, lender := range map[string]BorrowedPostingIndex{
		"lending index": LendPostings(index),
		"plain index":   LendPostings(decodingOnlyIndex{index}),
	} {
		err := lender.ScanWordBorrowed(
			t.Context(),
			yagomodel.WordHash("w1"),
			func(ScannedPosting) (bool, error) { return true, nil },
		)
		if !errors.Is(err, failure) {
			t.Fatalf("%s error = %v, want the scan failure", name, err)
		}
	}
}

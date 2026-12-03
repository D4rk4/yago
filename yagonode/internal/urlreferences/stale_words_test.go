package urlreferences

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestStaleWordsReturnsChunksForOwner(t *testing.T) {
	storage, references, _ := openScriptedReferences(t)
	owner := yagomodel.Hash("aaaaaaaaaaaa")
	otherOwner := yagomodel.Hash("aaaaaaaaaaab")
	words := []yagomodel.Hash{
		"000000000000", "111111111111", "222222222222", "333333333333",
		"444444444444", "555555555555", "666666666666",
	}
	live := map[yagomodel.Hash]struct{}{
		"111111111111": {},
		"444444444444": {},
	}
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		for _, word := range words {
			if err := references.PostingStored(tx, word, owner); err != nil {
				return err
			}
		}
		return references.PostingStored(tx, "777777777777", otherOwner)
	}); err != nil {
		t.Fatal(err)
	}

	first := []yagomodel.Hash{"000000000000", "222222222222"}
	assertStaleChunk(t, references, owner, live, first)
	assertStaleChunk(t, references, owner, live, first)
	assertWords(t, storage, references, owner, words)
	for _, chunk := range [][]yagomodel.Hash{
		first,
		{"333333333333", "555555555555"},
		{"666666666666"},
	} {
		assertStaleChunk(t, references, owner, live, chunk)
		if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
			for _, word := range chunk {
				if err := references.PostingPurged(tx, word, owner); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	assertStaleChunk(t, references, owner, live, nil)
	assertWords(t, storage, references, owner, []yagomodel.Hash{"111111111111", "444444444444"})
	assertWords(t, storage, references, otherOwner, []yagomodel.Hash{"777777777777"})
	count, err := references.ReferencedURLCount(t.Context())
	if err != nil || count != 2 {
		t.Fatalf("referenced URL count = %d, %v; want 2, nil", count, err)
	}
	if len(live) != 2 {
		t.Fatalf("live words changed: %v", live)
	}
}

func assertStaleChunk(
	t *testing.T,
	references *urlReferences,
	owner yagomodel.Hash,
	live map[yagomodel.Hash]struct{},
	want []yagomodel.Hash,
) {
	t.Helper()
	if err := references.vault.Update(t.Context(), func(tx *vault.Txn) error {
		got, err := references.StaleWords(t.Context(), tx, owner, live, 2)
		if err != nil {
			return err
		}
		if !slices.Equal(got, want) {
			return fmt.Errorf("stale words = %v, want %v", got, want)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func assertWords(
	t *testing.T,
	storage *vault.Vault,
	references *urlReferences,
	owner yagomodel.Hash,
	want []yagomodel.Hash,
) {
	t.Helper()
	if err := storage.View(t.Context(), func(tx *vault.Txn) error {
		got, err := references.WordsReferencing(tx, owner)
		if err != nil {
			return err
		}
		if !slices.Equal(got, want) {
			return fmt.Errorf("words = %v, want %v", got, want)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestStaleWordsRejectsNonpositiveLimit(t *testing.T) {
	storage, references, engine := openScriptedReferences(t)
	owner := yagomodel.Hash("aaaaaaaaaaaa")
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		return references.PostingStored(tx, "111111111111", owner)
	}); err != nil {
		t.Fatal(err)
	}
	scanFailure := errors.New("scan refused")
	engine.scanErrors[wordsByURLBucket] = scanFailure
	for _, limit := range []int{0, -1} {
		var got []yagomodel.Hash
		var queryErr error
		if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
			got, queryErr = references.StaleWords(t.Context(), tx, owner, nil, limit)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if queryErr == nil || errors.Is(queryErr, scanFailure) || len(got) != 0 {
			t.Fatalf("limit %d: words = %v, error = %v", limit, got, queryErr)
		}
	}
	engine.scanErrors[wordsByURLBucket] = nil
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		got, err := references.StaleWords(t.Context(), tx, owner, nil, 1)
		if err != nil {
			return err
		}
		if !slices.Equal(got, []yagomodel.Hash{"111111111111"}) {
			return fmt.Errorf("positive limit: words = %v", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestStaleWordsStopsAtLimitBeforeMalformedKey(t *testing.T) {
	storage, references, engine := openScriptedReferences(t)
	owner := yagomodel.Hash("aaaaaaaaaaaa")
	live := map[yagomodel.Hash]struct{}{"000000000000": {}}
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		for _, word := range []yagomodel.Hash{"000000000000", "111111111111"} {
			if err := references.PostingStored(tx, word, owner); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	engine.buckets[wordsByURLBucket][owner.String()+"2222222222222"] = []byte{}
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		got, err := references.StaleWords(t.Context(), tx, owner, live, 1)
		if err != nil {
			return err
		}
		if !slices.Equal(got, []yagomodel.Hash{"111111111111"}) {
			return fmt.Errorf("limited words = %v", got)
		}
		return nil
	}); err != nil {
		t.Fatalf("scan crossed its limit: %v", err)
	}
	var got []yagomodel.Hash
	var queryErr error
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		got, queryErr = references.StaleWords(t.Context(), tx, owner, live, 2)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if queryErr == nil || !strings.Contains(queryErr.Error(), "word by url key length 25") ||
		got != nil {
		t.Fatalf("malformed key: words = %v, error = %v", got, queryErr)
	}
}

type cancelOnCheck struct {
	context.Context
	cancel   context.CancelFunc
	checks   int
	cancelAt int
}

func (c *cancelOnCheck) Err() error {
	c.checks++
	if c.checks == c.cancelAt {
		c.cancel()
	}
	if err := c.Context.Err(); err != nil {
		return fmt.Errorf("test context: %w", err)
	}
	return nil
}

func TestStaleWordsCooperatesWithCancellation(t *testing.T) {
	storage, references, _ := openScriptedReferences(t)
	owner := yagomodel.Hash("aaaaaaaaaaaa")
	live := make(map[yagomodel.Hash]struct{})
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		for i := 0; i < 10; i++ {
			word := yagomodel.Hash(fmt.Sprintf("%012d", i))
			if i > 0 {
				live[word] = struct{}{}
			}
			if err := references.PostingStored(tx, word, owner); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	defer cancel()
	checking := &cancelOnCheck{Context: cancelled, cancel: cancel, cancelAt: 4}
	var got []yagomodel.Hash
	var queryErr error
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		got, queryErr = references.StaleWords(checking, tx, owner, live, 9)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(queryErr, context.Canceled) || got != nil {
		t.Fatalf("canceled scan: words = %v, error = %v", got, queryErr)
	}

	emptyOwner := yagomodel.Hash("bbbbbbbbbbbb")
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		got, queryErr = references.StaleWords(cancelled, tx, emptyOwner, nil, 1)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(queryErr, context.Canceled) || got != nil {
		t.Fatalf("canceled empty scan: words = %v, error = %v", got, queryErr)
	}
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		got, queryErr = references.StaleWords(t.Context(), tx, emptyOwner, nil, 1)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if queryErr != nil || len(got) != 0 {
		t.Fatalf("empty scan: words = %v, error = %v", got, queryErr)
	}
}

func TestStaleWordsReturnsCancellationAfterScan(t *testing.T) {
	storage, references, _ := openScriptedReferences(t)
	owner := yagomodel.Hash("aaaaaaaaaaaa")
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		return references.PostingStored(tx, "111111111111", owner)
	}); err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	defer cancel()
	checking := &cancelOnCheck{Context: cancelled, cancel: cancel, cancelAt: 3}
	var got []yagomodel.Hash
	var queryErr error
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		got, queryErr = references.StaleWords(checking, tx, owner, nil, 1)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(queryErr, context.Canceled) || got != nil {
		t.Fatalf("canceled completed scan: words = %v, error = %v", got, queryErr)
	}
}

func TestStaleWordsPreservesScanError(t *testing.T) {
	storage, references, engine := openScriptedReferences(t)
	scanFailure := errors.New("scan failed")
	engine.scanErrors[wordsByURLBucket] = scanFailure
	var got []yagomodel.Hash
	var queryErr error
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		got, queryErr = references.StaleWords(t.Context(), tx, "aaaaaaaaaaaa", nil, 1)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(queryErr, scanFailure) || got != nil {
		t.Fatalf("failed scan: words = %v, error = %v", got, queryErr)
	}
}

func TestPostingPurgedRemovesOnlyUnreferencedOwnerMarker(t *testing.T) {
	storage, references, engine := openScriptedReferences(t)
	owner := yagomodel.Hash("aaaaaaaaaaaa")
	otherOwner := yagomodel.Hash("aaaaaaaaaaab")
	word := yagomodel.Hash("111111111111")
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		if err := references.PostingStored(tx, word, owner); err != nil {
			return err
		}
		return references.PostingStored(tx, word, otherOwner)
	}); err != nil {
		t.Fatal(err)
	}
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		return references.PostingPurged(tx, word, owner)
	}); err != nil {
		t.Fatal(err)
	}
	if _, found := engine.buckets[referencedURLBucket][owner.String()]; found {
		t.Fatal("owner with no words kept its reference marker")
	}
	if _, found := engine.buckets[referencedURLBucket][otherOwner.String()]; !found {
		t.Fatal("other owner lost its reference marker")
	}
}

func TestPostingPurgedReturnsMalformedKeyError(t *testing.T) {
	storage, references, engine := openScriptedReferences(t)
	owner := yagomodel.Hash("aaaaaaaaaaaa")
	engine.buckets[wordsByURLBucket][owner.String()+"short"] = []byte{}
	var purgeErr error
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		purgeErr = references.PostingPurged(tx, "111111111111", owner)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if purgeErr == nil || !strings.Contains(purgeErr.Error(), "word by url key length 17") {
		t.Fatalf("malformed key: error = %v", purgeErr)
	}
}

func TestPostingPurgedStopsAfterFirstRemainingWord(t *testing.T) {
	storage, references, engine := openScriptedReferences(t)
	owner := yagomodel.Hash("aaaaaaaaaaaa")
	otherOwner := yagomodel.Hash("bbbbbbbbbbbb")
	purged := yagomodel.Hash("000000000000")
	remaining := yagomodel.Hash("AAAAAAAAAAAA")
	other := yagomodel.Hash("BBBBBBBBBBBB")

	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		for _, posting := range []wordByURL{
			{url: owner, word: purged},
			{url: owner, word: remaining},
			{url: otherOwner, word: other},
		} {
			if err := references.PostingStored(tx, posting.word, posting.url); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	engine.buckets[wordsByURLBucket][owner.String()+"zzzzzzzzzzzzz"] = []byte{}

	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		return references.PostingPurged(tx, purged, owner)
	}); err != nil {
		t.Fatalf("PostingPurged scanned past a remaining word: %v", err)
	}
	if _, found := engine.buckets[referencedURLBucket][owner.String()]; !found {
		t.Fatal("remaining word lost its reference marker")
	}
	if _, found := engine.buckets[wordsByURLBucket][string(wordByURL{url: owner, word: remaining}.key())]; !found {
		t.Fatal("remaining word was removed")
	}
	if _, found := engine.buckets[wordsByURLBucket][string(wordByURL{url: otherOwner, word: other}.key())]; !found {
		t.Fatal("other owner word was removed")
	}
}

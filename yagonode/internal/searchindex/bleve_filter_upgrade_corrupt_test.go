package searchindex

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blevesearch/bleve/v2"
	bolt "go.etcd.io/bbolt"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/shardvault"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestBleveFilterUpgradeKeepsUnreadableStoredRecord(t *testing.T) {
	documents := make([]documentstore.Document, 40)
	for position := range documents {
		documents[position] = documentstore.Document{
			NormalizedURL: fmt.Sprintf("https://upgrade.invalid/%02d", position),
			Title:         "amber lantern", Language: "en",
		}
	}
	root := filepath.Join(t.TempDir(), "vault")
	storage, err := shardvault.Open(root, 0)
	if err != nil {
		t.Fatal(err)
	}
	directory, receiver, err := documentstore.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	if receipt, err := receiver.Receive(
		t.Context(),
		documents,
	); err != nil ||
		len(receipt.CommittedDocuments) != len(documents) {
		t.Fatalf("store documents = %#v, %v", receipt, err)
	}
	corruptID := documentID(documents[len(documents)/2])
	var corruptKey vault.Key
	if err := storage.View(t.Context(), func(tx *vault.Txn) error {
		admission, found := tx.ReadBucketValue("document_locations", vault.Key(corruptID))
		if !found {
			return fmt.Errorf("document location missing")
		}
		corruptKey = append(append(vault.Key(nil), admission...), corruptID...)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := storage.Close(); err != nil {
		t.Fatal(err)
	}
	paths, err := filepath.Glob(filepath.Join(root, "*", "*", "*", "*.vlt"))
	if err != nil {
		t.Fatal(err)
	}
	corrupted := 0
	for _, path := range paths {
		db, err := bolt.Open(path, 0o600, nil)
		if err != nil {
			t.Fatal(err)
		}
		err = db.Update(func(tx *bolt.Tx) error {
			bucket := tx.Bucket([]byte("documents_ordered"))
			if bucket != nil && bucket.Get(corruptKey) != nil {
				corrupted++
				return bucket.Put(corruptKey, []byte{0x7f})
			}
			return nil
		})
		if closeErr := db.Close(); err != nil || closeErr != nil {
			t.Fatalf("corrupt value: %v, close: %v", err, closeErr)
		}
	}
	if corrupted != 1 {
		t.Fatalf("corrupted values = %d, want 1", corrupted)
	}
	storage, err = shardvault.Open(root, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	directory, _, err = documentstore.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := directory.Document(t.Context(), corruptID); err != nil || found {
		t.Fatalf("corrupt document = found %t, error %v", found, err)
	}
	if found, err := directory.(documentstore.DocumentPresence).DocumentExists(
		t.Context(),
		corruptID,
	); err != nil ||
		!found {
		t.Fatalf("corrupt value presence = %t, %v", found, err)
	}
	index := newFilterUpgradeFixture(t, documents)
	index.documents = directory
	index.documentPresence = directory.(documentstore.DocumentPresence)
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	index.startBleveFilterUpgrade(nil)
	select {
	case <-index.filterUpgradeDone:
	case <-time.After(5 * time.Second):
		t.Fatal("filter upgrade did not finish")
	}
	versioned := filterParityHits(
		t,
		index.alias,
		bleveFilterTerm(bleveFilterSchemaField, bleveFilterSchema),
	)
	if len(versioned) != len(documents)-1 {
		t.Errorf("versioned documents = %d, want %d", len(versioned), len(documents)-1)
	}
	held, err := diskShard(index.shards, corruptID).Document(corruptID)
	if err != nil || held == nil {
		t.Errorf("unreadable index entry = %v, %v", held, err)
	}
	query := withBleveFilterCandidates(bleve.NewMatchAllQuery(), SearchRequest{Language: "fr"})
	candidates := filterParityHits(t, index.alias, query)
	if len(candidates) != 1 || candidates[0].ID != corruptID {
		t.Errorf("residual candidates = %#v", candidates)
	}
	if text := logs.String(); strings.Count(text, `"level":"WARN"`) != 1 ||
		!strings.Contains(text, `"documents":1`) {
		t.Errorf("unreadable document log = %s", text)
	}
}

type filterUpgradeReadFailure struct {
	documentstore.DocumentDirectory
	id  string
	err error
}

func (directory filterUpgradeReadFailure) Document(
	ctx context.Context,
	id string,
) (documentstore.Document, bool, error) {
	if id == directory.id {
		return documentstore.Document{}, false, directory.err
	}
	return directory.DocumentDirectory.Document(ctx, id)
}

type filterUpgradePresenceCancellation struct {
	cancel context.CancelFunc
}

func (presence filterUpgradePresenceCancellation) DocumentExists(
	context.Context,
	string,
) (bool, error) {
	presence.cancel()
	return true, nil
}

func TestBleveFilterUpgradeKeepsWrappedCorruptValue(t *testing.T) {
	documents := filterBudgetDocuments()[:3]
	index := newFilterUpgradeFixture(t, documents)
	corruptID := documentID(documents[1])
	index.documents = filterUpgradeReadFailure{
		DocumentDirectory: index.documents,
		id:                corruptID,
		err:               fmt.Errorf("read value: %w", vault.ErrCorruptValue),
	}
	if upgraded, err := index.upgradeBleveFilters(
		t.Context(),
		nil,
		time.Millisecond,
	); err != nil ||
		upgraded != 2 {
		t.Fatalf("upgrade = %d, %v", upgraded, err)
	}
	if hits := filterParityHits(
		t,
		index.alias,
		bleveFilterTerm(bleveFilterSchemaField, bleveFilterSchema),
	); len(
		hits,
	) != 2 {
		t.Fatalf("versioned documents = %d, want 2", len(hits))
	}
	candidate := withBleveFilterCandidates(
		bleve.NewMatchAllQuery(),
		SearchRequest{Language: "unmatched"},
	)
	if hits := filterParityHits(
		t,
		index.alias,
		candidate,
	); len(hits) != 1 ||
		hits[0].ID != corruptID {
		t.Fatalf("unreadable residual candidate = %#v", hits)
	}
}

func TestBleveFilterUpgradeChecksOrphanPresence(t *testing.T) {
	document := filterBudgetDocuments()[0]
	id := documentID(document)
	index := newFilterUpgradeFixture(t, []documentstore.Document{document})
	directory := index.documents.(*fakeDocumentDirectory)
	delete(directory.documents, id)
	failure := errors.New("presence failure")
	directory.presenceErr = failure
	if _, _, err := testUpgradeBleveFilterBatch(
		index,
		t.Context(),
		[]string{id},
	); !errors.Is(
		err,
		failure,
	) {
		t.Fatalf("presence error = %v", err)
	}
	if held, err := diskShard(index.shards, id).Document(id); err != nil || held == nil {
		t.Fatalf("entry after presence error = %v, %v", held, err)
	}
	directory.presenceErr = nil
	if written, skipped, err := testUpgradeBleveFilterBatch(
		index,
		t.Context(),
		[]string{id},
	); err != nil || written != 1 ||
		skipped != 0 {
		t.Fatalf("orphan removal = %d, %d, %v", written, skipped, err)
	}
	if held, err := diskShard(index.shards, id).Document(id); err != nil || held != nil {
		t.Fatalf("entry after orphan removal = %v, %v", held, err)
	}
}

func TestBleveFilterUpgradeRetainsUnverifiedAbsence(t *testing.T) {
	document := filterBudgetDocuments()[0]
	id := documentID(document)
	index := newFilterUpgradeFixture(t, []documentstore.Document{document})
	delete(index.documents.(*fakeDocumentDirectory).documents, id)
	index.documentPresence = nil
	if written, skipped, err := testUpgradeBleveFilterBatch(
		index,
		t.Context(),
		[]string{id},
	); err != nil || written != 0 ||
		skipped != 1 {
		t.Fatalf("unverified absence = %d, %d, %v", written, skipped, err)
	}
	if held, err := diskShard(index.shards, id).Document(id); err != nil || held == nil {
		t.Fatalf("unverified index entry = %v, %v", held, err)
	}
}

func TestBleveFilterUpgradeStopsAfterPresenceCancellation(t *testing.T) {
	document := filterBudgetDocuments()[0]
	id := documentID(document)
	index := newFilterUpgradeFixture(t, []documentstore.Document{document})
	delete(index.documents.(*fakeDocumentDirectory).documents, id)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	index.documentPresence = filterUpgradePresenceCancellation{cancel: cancel}
	if _, _, err := testUpgradeBleveFilterBatch(
		index,
		ctx,
		[]string{id},
	); !errors.Is(
		err,
		context.Canceled,
	) {
		t.Fatalf("presence cancellation = %v", err)
	}
	if held, err := diskShard(index.shards, id).Document(id); err != nil || held == nil {
		t.Fatalf("entry after presence cancellation = %v, %v", held, err)
	}
}

func TestBleveFilterUpgradeStopsForClosedVault(t *testing.T) {
	storage, err := shardvault.Open(filepath.Join(t.TempDir(), "vault"), 0)
	if err != nil {
		t.Fatal(err)
	}
	directory, receiver, err := documentstore.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	document := documentstore.Document{
		NormalizedURL: "https://upgrade.invalid/closed",
		Title:         "amber lantern",
	}
	if _, err := receiver.Receive(t.Context(), []documentstore.Document{document}); err != nil {
		t.Fatal(err)
	}
	index := newFilterUpgradeFixture(t, []documentstore.Document{document})
	index.documents = directory
	index.documentPresence = directory.(documentstore.DocumentPresence)
	if err := storage.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := index.upgradeBleveFilters(t.Context(), nil, time.Millisecond); err == nil {
		t.Fatal("closed vault did not stop the upgrade")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := index.upgradeBleveFilters(
		ctx,
		nil,
		time.Millisecond,
	); !errors.Is(
		err,
		context.Canceled,
	) {
		t.Fatalf("canceled upgrade error = %v", err)
	}
	held, err := diskShard(index.shards, documentID(document)).Document(documentID(document))
	if err != nil || held == nil {
		t.Fatalf("closed vault index entry = %v, %v", held, err)
	}
}

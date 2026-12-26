package yagonode

import (
	"errors"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/memvault"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const revisedPageURL = "https://example.test/revised"

func revisedPage(
	t *testing.T,
	observedAt time.Time,
	words ...string,
) yagocrawlcontract.IngestBatch {
	t.Helper()
	hash, err := yagomodel.HashURL(revisedPageURL)
	if err != nil {
		t.Fatal(err)
	}
	batch := yagocrawlcontract.IngestBatch{
		SourceURL: revisedPageURL, ObservedAt: observedAt,
		ObservationID: observedAt.Format(time.RFC3339Nano),
	}
	for _, word := range words {
		batch.Postings = append(batch.Postings, yagomodel.RWIPosting{
			WordHash:   yagomodel.WordHash(word),
			Properties: map[string]string{yagomodel.ColURLHash: hash.Hash().String()},
		})
	}

	return batch
}

func TestChangedPageKeepsItsOldPostingsUntilTheNewOnesAreStored(t *testing.T) {
	storageVault, err := memvault.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storageVault.Close() })
	storage, err := openNodeStorage(t.Context(), storageVault, "")
	if err != nil {
		t.Fatal(err)
	}
	pressure := &nodeGrowthAdmission{}
	storage = storageWithGrowthAdmission(storage, pressure)
	stream := make(conditionalIngestStream, 1)
	ingest, err := openCrawlIngestRuntime(crawlConfig{}, storage, storageVault, stream)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(runRedirectConsumer(t, ingest.consumer))

	firstObserved := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for step, test := range []struct {
		words    []string
		pressure error
		outcome  string
		stored   map[string]bool
	}{
		{
			words: []string{"stale", "kept"}, outcome: "ack",
			stored: map[string]bool{"stale": true, "kept": true, "new": false},
		},
		{
			words: []string{"kept", "new"}, pressure: errors.New("pressure"), outcome: "nak",
			stored: map[string]bool{"stale": true, "kept": true, "new": false},
		},
		{
			words: []string{"kept", "new"}, outcome: "ack",
			stored: map[string]bool{"stale": false, "kept": true, "new": true},
		},
	} {
		pressure.err = test.pressure
		settled := make(chan string, 1)
		stream <- redirectSettlingDelivery(revisedPage(t, firstObserved.Add(time.Duration(step)*time.Hour), test.words...), settled)
		if outcome := awaitRedirectSettlement(t, settled); outcome != test.outcome {
			t.Fatalf("step %d: outcome = %q", step, outcome)
		}
		requireStoredWords(t, storageVault, storage, test.stored)
	}
}

func requireStoredWords(
	t *testing.T,
	storageVault *vault.Vault,
	storage nodeStorage,
	want map[string]bool,
) {
	t.Helper()
	for word, present := range want {
		count, err := storage.postings.RWIURLCount(t.Context(), yagomodel.WordHash(word))
		if err != nil || (count == 1) != present {
			t.Fatalf("postings of %q = %d, %v, want present %v", word, count, err, present)
		}
	}
	hash, err := yagomodel.HashURL(revisedPageURL)
	if err != nil {
		t.Fatal(err)
	}
	if err := storageVault.View(t.Context(), func(tx *vault.Txn) error {
		words, err := storage.references.WordsReferencing(tx, hash.Hash())
		if len(words) != 2 {
			t.Errorf("referencing words = %d", len(words))
		}

		if err != nil {
			t.Errorf("WordsReferencing: %v", err)
		}

		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

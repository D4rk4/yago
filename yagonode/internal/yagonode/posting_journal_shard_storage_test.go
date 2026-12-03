package yagonode

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/rwi"
	"github.com/D4rk4/yago/yagonode/internal/shardvault"
)

func TestPostingJournalShortRecordSurvivesShardReopen(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "vault")
	storage, err := shardvault.Open(directory, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := rwi.OpenPostingJournal(context.Background(), storage)
	if err != nil {
		t.Fatal(err)
	}
	revision := boundedJournalRevision()
	inserted, err := journal.Append(context.Background(), revision)
	if err != nil || !inserted {
		t.Fatalf("append = %t/%v", inserted, err)
	}
	found, err := journal.Lookup(context.Background(), revision.Identity, revision.Fingerprint)
	if err != nil || !found {
		t.Fatalf("lookup before reopen = %t/%v", found, err)
	}
	if err := storage.Close(); err != nil {
		t.Fatal(err)
	}
	storage, err = shardvault.Open(directory, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = storage.Close() }()
	journal, err = rwi.OpenPostingJournal(context.Background(), storage)
	if err != nil {
		t.Fatal(err)
	}
	found, err = journal.Lookup(context.Background(), revision.Identity, revision.Fingerprint)
	if err != nil || !found {
		t.Fatalf("lookup after reopen = %t/%v", found, err)
	}
	inserted, err = journal.Append(context.Background(), revision)
	if err != nil || inserted {
		t.Fatalf("duplicate after reopen = %t/%v", inserted, err)
	}
}

func boundedJournalRevision() rwi.PostingJournalRevision {
	return rwi.PostingJournalRevision{
		Identity: rwi.PostingJournalIdentity{
			Source: [32]byte{1}, Owner: "AAAAAAAAAAAA",
			ObservedAt: time.Unix(1, 123).UTC(), ObservationID: "a",
		},
		Fingerprint: [32]byte{1, 1},
		Postings: []yagomodel.RWIPosting{{
			WordHash: "BBBBBBBBBBBB",
			Properties: map[string]string{
				yagomodel.ColURLHash: "AAAAAAAAAAAA", "extra": "a",
			},
		}},
	}
}

package yagonode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/crawlresults"
	"github.com/D4rk4/yago/yagonode/internal/memvault"
	"github.com/D4rk4/yago/yagonode/internal/rwi"
)

func TestPostingObservationConfirmationTranslatesHistoryEvidence(t *testing.T) {
	storage, err := memvault.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	history, err := crawlresults.OpenURLObservationHistory(storage)
	if err != nil {
		t.Fatal(err)
	}
	batch := yagocrawlcontract.IngestBatch{
		SourceURL:     "https://example.org/page",
		ObservationID: "removed",
		ObservedAt:    time.Date(2026, 9, 1, 8, 0, 0, 123, time.UTC),
		Removed:       true,
	}
	if err := history.Complete(t.Context(), []yagocrawlcontract.IngestBatch{batch}); err != nil {
		t.Fatal(err)
	}
	encoded, err := hex.DecodeString(
		"ecbd5d7dd79125e9d0f31f18954362746f334d8e740ad699ca570691e71d3f9a",
	)
	if err != nil {
		t.Fatal(err)
	}
	var fingerprint [32]byte
	copy(fingerprint[:], encoded)
	identity := rwi.PostingJournalIdentity{
		Source: sha256.Sum256([]byte(batch.SourceURL)), Owner: "AAAAAAAAAAAA",
		ObservedAt: batch.ObservedAt, ObservationID: batch.ObservationID,
	}
	adapter := postingObservationConfirmation{history: history}
	var confirmation rwi.PostingJournalConfirmation = adapter
	confirmed, err := confirmation.ConfirmPostingRevision(t.Context(), identity, fingerprint)
	if err != nil || !confirmed {
		t.Fatalf("matching evidence = %t, %v", confirmed, err)
	}
	changed := fingerprint
	changed[0] ^= 0xff
	confirmed, err = confirmation.ConfirmPostingRevision(t.Context(), identity, changed)
	if confirmed || err == nil {
		t.Fatalf("conflicting fingerprint = %t, %v", confirmed, err)
	}
	later := identity
	later.ObservedAt = later.ObservedAt.Add(time.Second)
	confirmed, err = confirmation.ConfirmPostingRevision(t.Context(), later, fingerprint)
	if err != nil || confirmed {
		t.Fatalf("later marker = %t, %v", confirmed, err)
	}
	later = identity
	later.ObservationID = "z"
	confirmed, err = confirmation.ConfirmPostingRevision(t.Context(), later, fingerprint)
	if err != nil || confirmed {
		t.Fatalf("later ID = %t, %v", confirmed, err)
	}
	unrelated := identity
	unrelated.Source = sha256.Sum256([]byte("https://example.org/other"))
	confirmed, err = confirmation.ConfirmPostingRevision(t.Context(), unrelated, fingerprint)
	if err != nil || confirmed {
		t.Fatalf("unrelated source = %t, %v", confirmed, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	confirmed, err = confirmation.ConfirmPostingRevision(ctx, identity, fingerprint)
	if confirmed || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled confirmation = %t, %v", confirmed, err)
	}
	confirmed, err = confirmation.ConfirmPostingRevision(t.Context(), identity, fingerprint)
	if err != nil || !confirmed {
		t.Fatalf("retry = %t, %v", confirmed, err)
	}
}

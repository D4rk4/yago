package crawlresults

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func confirmationFixture(t *testing.T) (yagocrawlcontract.IngestBatch, [32]byte, [32]byte) {
	t.Helper()
	batch := historyBatch("removed", time.Date(2026, 9, 1, 8, 0, 0, 123, time.UTC))
	batch.Removed = true
	source := sha256.Sum256([]byte(batch.SourceURL))
	encoded, err := hex.DecodeString(
		"ecbd5d7dd79125e9d0f31f18954362746f334d8e740ad699ca570691e71d3f9a",
	)
	if err != nil {
		t.Fatal(err)
	}
	var fingerprint [32]byte
	copy(fingerprint[:], encoded)
	return batch, source, fingerprint
}

func completedConfirmationFixture(
	t *testing.T,
) (*URLObservationHistory, *completionEngine, yagocrawlcontract.IngestBatch, [32]byte, [32]byte) {
	t.Helper()
	history, engine := openCompletionHistory(t)
	batch, source, fingerprint := confirmationFixture(t)
	if err := history.Complete(t.Context(), []yagocrawlcontract.IngestBatch{batch}); err != nil {
		t.Fatal(err)
	}
	return history, engine, batch, source, fingerprint
}

func TestObservationConfirmationMissingAndUnrelatedSource(t *testing.T) {
	history, engine, batch, source, fingerprint := completedConfirmationFixture(t)
	key := string(source[:])
	before := bytes.Clone(engine.buckets[urlObservationBucket][key])
	otherSource := sha256.Sum256([]byte("https://example.org/other"))
	var views, reads int
	engine.afterRead = func() { reads++ }
	engine.view = func(fn func(vault.EngineTxn) error) error {
		views++
		var selected string
		if err := fn(singleKeyObservationTxn{
			completionTxn: completionTxn{engine: engine}, key: &selected,
		}); err != nil {
			return err
		}
		if selected != string(otherSource[:]) {
			return fmt.Errorf("selected wrong source key")
		}
		return nil
	}
	confirmed, err := history.ConfirmObservation(
		t.Context(),
		otherSource,
		batch.ObservedAt,
		batch.ObservationID,
		fingerprint,
	)
	if err != nil || confirmed {
		t.Fatalf("unrelated source = %t, %v; want false, nil", confirmed, err)
	}
	if views != 1 || reads != 1 {
		t.Fatalf("views/reads = %d/%d, want 1/1", views, reads)
	}
	if !bytes.Equal(engine.buckets[urlObservationBucket][key], before) {
		t.Fatal("confirmation changed the existing record")
	}
}

func TestObservationConfirmationOrderingAndEvidence(t *testing.T) {
	base := time.Date(2026, 9, 1, 8, 0, 0, 123, time.UTC)
	tests := []struct {
		name        string
		storedTime  time.Time
		storedID    string
		fingerprint string
		want        bool
		wantErr     error
	}{
		{name: "equal matching", storedTime: base, storedID: "removed", want: true},
		{
			name:        "equal conflict",
			storedTime:  base,
			storedID:    "removed",
			fingerprint: string(bytes.Repeat([]byte("1"), 64)),
			wantErr:     errObservationEvidenceConflict,
		},
		{
			name:       "older time before ID",
			storedTime: base.Add(-time.Second),
			storedID:   "z",
			want:       false,
		},
		{
			name:        "newer time before ID",
			storedTime:  base.Add(time.Second),
			storedID:    "a",
			fingerprint: string(bytes.Repeat([]byte("1"), 64)),
			want:        true,
		},
		{name: "older ID at equal time", storedTime: base, storedID: "a", want: false},
		{name: "newer ID at equal time", storedTime: base, storedID: "z", want: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			history, engine, batch, source, fingerprint := completedConfirmationFixture(t)
			key := string(source[:])
			var record urlObservationRecord
			if err := json.Unmarshal(
				engine.buckets[urlObservationBucket][key],
				&record,
			); err != nil {
				t.Fatal(err)
			}
			record.ObservedAt = test.storedTime
			record.ObservationID = test.storedID
			if test.fingerprint != "" {
				record.Fingerprint = test.fingerprint
			}
			raw, err := json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			engine.buckets[urlObservationBucket][key] = bytes.Clone(raw)
			confirmed, err := history.ConfirmObservation(
				t.Context(),
				source,
				batch.ObservedAt,
				batch.ObservationID,
				fingerprint,
			)
			if confirmed != test.want || !errors.Is(err, test.wantErr) {
				t.Fatalf(
					"confirmation = %t, %v; want %t, %v",
					confirmed,
					err,
					test.want,
					test.wantErr,
				)
			}
			if !bytes.Equal(engine.buckets[urlObservationBucket][key], raw) {
				t.Fatal("confirmation changed the stored record")
			}
		})
	}
}

func TestObservationConfirmationEvidenceClassification(t *testing.T) {
	for _, order := range []struct {
		name  string
		delta time.Duration
	}{
		{name: "older", delta: -time.Second},
		{name: "equal"},
		{name: "newer", delta: time.Second},
	} {
		for _, evidence := range []struct {
			name    string
			version int
			value   string
			wantErr error
		}{
			{name: "legacy"},
			{name: "unsupported", version: 2, value: string(bytes.Repeat([]byte("a"), 64)), wantErr: errObservationEvidenceUnsupported},
			{name: "malformed", version: 1, value: "bad", wantErr: errObservationEvidenceMalformed},
		} {
			t.Run(order.name+"/"+evidence.name, func(t *testing.T) {
				want, wantErr := false, evidence.wantErr
				if evidence.name == "legacy" && order.name == "equal" {
					wantErr = errObservationEvidenceLegacy
				}
				if evidence.name == "legacy" && order.name == "newer" {
					want = true
				}
				verifyConfirmationEvidence(t, order.delta, confirmationEvidence{
					version: evidence.version,
					value:   evidence.value,
					want:    want,
					wantErr: wantErr,
				})
			})
		}
	}
}

type confirmationEvidence struct {
	version int
	value   string
	want    bool
	wantErr error
}

func verifyConfirmationEvidence(t *testing.T, delta time.Duration, evidence confirmationEvidence) {
	t.Helper()
	history, engine, batch, source, fingerprint := completedConfirmationFixture(t)
	key := string(source[:])
	var record urlObservationRecord
	if err := json.Unmarshal(engine.buckets[urlObservationBucket][key], &record); err != nil {
		t.Fatal(err)
	}
	record.ObservedAt = record.ObservedAt.Add(delta)
	record.FingerprintVersion = evidence.version
	record.Fingerprint = evidence.value
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	engine.buckets[urlObservationBucket][key] = bytes.Clone(raw)
	confirmed, err := history.ConfirmObservation(
		t.Context(), source, batch.ObservedAt, batch.ObservationID, fingerprint,
	)
	if confirmed != evidence.want || !errors.Is(err, evidence.wantErr) {
		t.Fatalf(
			"confirmation = %t, %v; want %t, %v",
			confirmed,
			err,
			evidence.want,
			evidence.wantErr,
		)
	}
	if !bytes.Equal(engine.buckets[urlObservationBucket][key], raw) {
		t.Fatal("confirmation changed the stored record")
	}
}

func TestObservationConfirmationInvalidStoredIdentityAndJSON(t *testing.T) {
	for _, test := range []struct {
		name string
		raw  string
	}{
		{name: "missing identity", raw: `{"ObservedAt":"2026-09-01T08:00:01Z"}`},
		{name: "invalid JSON", raw: `{`},
	} {
		t.Run(test.name, func(t *testing.T) {
			history, engine, batch, source, fingerprint := completedConfirmationFixture(t)
			key := string(source[:])
			engine.buckets[urlObservationBucket][key] = []byte(test.raw)
			confirmed, err := history.ConfirmObservation(
				t.Context(),
				source,
				batch.ObservedAt,
				batch.ObservationID,
				fingerprint,
			)
			if confirmed || err == nil {
				t.Fatalf("invalid stored record = %t, %v", confirmed, err)
			}
			if string(engine.buckets[urlObservationBucket][key]) != test.raw {
				t.Fatal("confirmation changed the invalid record")
			}
		})
	}
}

func TestObservationConfirmationValidatesInput(t *testing.T) {
	history, engine, batch, source, fingerprint := completedConfirmationFixture(t)
	var views int
	engine.view = func(fn func(vault.EngineTxn) error) error {
		views++
		return fn(completionTxn{engine: engine})
	}
	for _, test := range []struct {
		name string
		at   time.Time
		id   string
	}{
		{name: "empty ID", at: batch.ObservedAt},
		{name: "invalid UTF-8", at: batch.ObservedAt, id: string([]byte{0xff})},
		{name: "invalid time", at: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC), id: batch.ObservationID},
	} {
		t.Run(test.name, func(t *testing.T) {
			confirmed, err := history.ConfirmObservation(
				t.Context(),
				source,
				test.at,
				test.id,
				fingerprint,
			)
			if confirmed || err == nil {
				t.Fatalf("invalid input = %t, %v", confirmed, err)
			}
		})
	}
	if views != 0 {
		t.Fatalf("invalid inputs caused %d storage views", views)
	}
	confirmed, err := history.ConfirmObservation(
		t.Context(),
		source,
		batch.ObservedAt,
		batch.ObservationID,
		fingerprint,
	)
	if err != nil || !confirmed {
		t.Fatalf("valid retry = %t, %v", confirmed, err)
	}
}

func TestObservationConfirmationAcceptsZeroTime(t *testing.T) {
	history, _ := openCompletionHistory(t)
	batch := historyBatch("zero", time.Time{})
	if err := history.Complete(t.Context(), []yagocrawlcontract.IngestBatch{batch}); err != nil {
		t.Fatal(err)
	}
	source := sha256.Sum256([]byte(batch.SourceURL))
	encoded, _, err := observationFingerprint(batch)
	if err != nil {
		t.Fatal(err)
	}
	var fingerprint [32]byte
	if _, err := hex.Decode(fingerprint[:], []byte(encoded)); err != nil {
		t.Fatal(err)
	}
	confirmed, err := history.ConfirmObservation(
		t.Context(),
		source,
		time.Time{},
		batch.ObservationID,
		fingerprint,
	)
	if err != nil || !confirmed {
		t.Fatalf("zero-time confirmation = %t, %v", confirmed, err)
	}
}

func TestObservationConfirmationFaultPrecedesValidationAndRead(t *testing.T) {
	history, engine, _, source, fingerprint := completedConfirmationFixture(t)
	failure := errors.New("uncertain completion")
	history.fault = failure
	views := 0
	engine.view = func(fn func(vault.EngineTxn) error) error {
		views++
		return fn(completionTxn{engine: engine})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	confirmed, err := history.ConfirmObservation(ctx, source, time.Time{}, "", fingerprint)
	if confirmed || !errors.Is(err, failure) || views != 0 {
		t.Fatalf("fault priority = %t, %v, %d views", confirmed, err, views)
	}
}

func TestObservationConfirmationCancellationAndReadFailure(t *testing.T) {
	history, engine, batch, source, fingerprint := completedConfirmationFixture(t)
	failure := errors.New("read failed")
	var views int
	engine.view = func(fn func(vault.EngineTxn) error) error {
		views++
		return failure
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	confirmed, err := history.ConfirmObservation(
		ctx,
		source,
		batch.ObservedAt,
		batch.ObservationID,
		fingerprint,
	)
	if confirmed || !errors.Is(err, context.Canceled) || views != 0 {
		t.Fatalf("canceled confirmation = %t, %v, %d views", confirmed, err, views)
	}
	confirmed, err = history.ConfirmObservation(
		t.Context(),
		source,
		batch.ObservedAt,
		batch.ObservationID,
		fingerprint,
	)
	if confirmed || !errors.Is(err, failure) || views != 1 {
		t.Fatalf("failed read = %t, %v, %d views", confirmed, err, views)
	}
	admitted, stop := context.WithCancel(t.Context())
	defer stop()
	var reads int
	engine.afterRead = func() { reads++ }
	engine.view = func(fn func(vault.EngineTxn) error) error {
		stop()
		return fn(completionTxn{engine: engine})
	}
	confirmed, err = history.ConfirmObservation(
		admitted,
		source,
		batch.ObservedAt,
		batch.ObservationID,
		fingerprint,
	)
	if confirmed || !errors.Is(err, context.Canceled) || reads != 0 {
		t.Fatalf("cancellation before read = %t, %v, %d reads", confirmed, err, reads)
	}
	engine.view = nil
	confirmed, err = history.ConfirmObservation(
		t.Context(),
		source,
		batch.ObservedAt,
		batch.ObservationID,
		fingerprint,
	)
	if err != nil || !confirmed {
		t.Fatalf("healthy retry = %t, %v", confirmed, err)
	}
}

func TestObservationConfirmationWaitsForCompletion(t *testing.T) {
	for _, failed := range []bool{false, true} {
		name := "success"
		if failed {
			name = "uncertain failure"
		}
		t.Run(name, func(t *testing.T) {
			verifyConfirmationWaits(t, failed)
		})
	}
}

func verifyConfirmationWaits(t *testing.T, failed bool) {
	t.Helper()
	history, engine := openCompletionHistory(t)
	batch, source, fingerprint := confirmationFixture(t)
	visible := make(chan struct{})
	release := make(chan struct{})
	failure := errors.New("commit failed")
	var reads atomic.Int32
	engine.view = func(fn func(vault.EngineTxn) error) error {
		reads.Add(1)
		return fn(completionTxn{engine: engine})
	}
	engine.update = func(fn func(vault.EngineTxn) error) error {
		if err := fn(completionTxn{engine: engine, writable: true}); err != nil {
			return err
		}
		close(visible)
		<-release
		if failed {
			return failure
		}
		return nil
	}
	completed := make(chan error, 1)
	go func() { completed <- history.Complete(context.Background(), []yagocrawlcontract.IngestBatch{batch}) }()
	<-visible
	type result struct {
		confirmed bool
		err       error
	}
	started := make(chan struct{})
	confirmation := make(chan result, 1)
	go func() {
		close(started)
		confirmed, err := history.ConfirmObservation(
			context.Background(),
			source,
			batch.ObservedAt,
			batch.ObservationID,
			fingerprint,
		)
		confirmation <- result{confirmed, err}
	}()
	<-started
	select {
	case got := <-confirmation:
		close(release)
		<-completed
		t.Fatalf("confirmation returned before completion: %+v", got)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	completionErr := <-completed
	got := <-confirmation
	if failed {
		if !errors.Is(completionErr, failure) || got.confirmed || !errors.Is(got.err, failure) ||
			reads.Load() != 0 {
			t.Fatalf(
				"uncertain completion = %v; confirmation = %+v; reads = %d",
				completionErr,
				got,
				reads.Load(),
			)
		}
		return
	}
	if completionErr != nil || !got.confirmed || got.err != nil || reads.Load() != 1 {
		t.Fatalf(
			"completion = %v; confirmation = %+v; reads = %d",
			completionErr,
			got,
			reads.Load(),
		)
	}
}

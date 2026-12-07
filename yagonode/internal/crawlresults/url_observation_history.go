package crawlresults

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/observationorder"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const urlObservationBucket vault.Name = "crawl_url_observations"

type observationDisposition uint8

const (
	observationApply observationDisposition = iota
	observationDuplicate
	observationSuperseded
	observationScheduleOnly
)

type urlObservationRecord struct {
	ObservedAt         time.Time
	ObservationID      string
	AbsorbedRevision   *yagocrawlcontract.DocumentRevision `json:",omitempty"`
	FingerprintVersion int                                 `json:",omitempty"`
	Fingerprint        string                              `json:",omitempty"`
	Requested          *urlObservationRecord               `json:",omitempty"`
	TargetOnly         bool                                `json:",omitempty"`
	RequestedOnly      bool                                `json:",omitempty"`
}

type urlObservationCodec = vault.JSONCodec[urlObservationRecord]

type observationHistory interface {
	Begin(context.Context, []yagocrawlcontract.IngestBatch) ([]observationDisposition, error)
	Complete(context.Context, []yagocrawlcontract.IngestBatch) error
}

type URLObservationHistory struct {
	vault   *vault.Vault
	records *vault.Collection[urlObservationRecord]
	gate    sync.Mutex
	fault   error
}

func OpenURLObservationHistory(v *vault.Vault) (*URLObservationHistory, error) {
	records, err := vault.Register(v, urlObservationBucket, urlObservationCodec{})
	if err != nil {
		return nil, fmt.Errorf("register URL observation history: %w", err)
	}

	return &URLObservationHistory{vault: v, records: records}, nil
}

func (h *URLObservationHistory) Begin(
	ctx context.Context,
	batches []yagocrawlcontract.IngestBatch,
) ([]observationDisposition, error) {
	h.gate.Lock()
	defer h.gate.Unlock()
	if h.fault != nil {
		return nil, fmt.Errorf("begin URL observations: %w", h.fault)
	}
	candidates, err := prepareObservationCandidates(batches, nil)
	if err != nil {
		return nil, fmt.Errorf("begin URL observations: %w", err)
	}
	dispositions := make([]observationDisposition, len(candidates))
	for index, candidate := range candidates {
		disposition, err := h.candidateDisposition(ctx, candidate)
		if err != nil {
			return nil, fmt.Errorf("begin URL observations: %w", err)
		}
		dispositions[index] = disposition
	}

	return dispositions, nil
}

func observationRecordDisposition(
	record, current urlObservationRecord,
	found bool,
) (observationDisposition, error) {
	if !found {
		return observationApply, nil
	}
	switch compareObservations(record, current) {
	case -1:
		return observationSuperseded, nil
	case 0:
		if err := compareObservationEvidence(record, current); err != nil {
			return observationApply, err
		}
		return observationDuplicate, nil
	default:
		return observationApply, nil
	}
}

func (h *URLObservationHistory) Complete(
	ctx context.Context,
	batches []yagocrawlcontract.IngestBatch,
) error {
	return h.CompleteAbsorbed(
		ctx,
		batches,
		make([]*yagocrawlcontract.DocumentRevision, len(batches)),
	)
}

func observationRecord(batch yagocrawlcontract.IngestBatch) (urlObservationRecord, error) {
	if batch.ObservationID != "" {
		return observationRecordWithEncodedBatch(batch, nil), nil
	}
	data, err := yagocrawlcontract.MarshalIngestBatch(batch)
	if err != nil {
		return urlObservationRecord{}, fmt.Errorf("identify URL observation: %w", err)
	}
	return observationRecordWithEncodedBatch(batch, data), nil
}

func observationRecordWithEncodedBatch(
	batch yagocrawlcontract.IngestBatch,
	data []byte,
) urlObservationRecord {
	observedAt := batch.ObservedAt
	if observedAt.IsZero() {
		observedAt = batch.Document.FetchedAt
	}
	if !observedAt.IsZero() {
		observedAt = observedAt.UTC()
	}
	observationID := batch.ObservationID
	if observationID == "" {
		identity := sha256.Sum256(data)
		observationID = hex.EncodeToString(identity[:])
	}

	return urlObservationRecord{
		ObservedAt:    observedAt,
		ObservationID: observationID,
	}
}

func compareObservations(candidate, current urlObservationRecord) int {
	return observationorder.Observation{
		ObservedAt: candidate.ObservedAt, ObservationID: candidate.ObservationID,
	}.Compare(observationorder.Observation{
		ObservedAt: current.ObservedAt, ObservationID: current.ObservationID,
	})
}

func observationURLKey(sourceURL string) vault.Key {
	identity := sha256.Sum256([]byte(sourceURL))

	return vault.Key(identity[:])
}

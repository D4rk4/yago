package crawlresults

import (
	"context"
	"fmt"
	"unicode/utf8"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type observationCandidate struct {
	sourceURL string
	record    urlObservationRecord
}

type observationIdentity struct {
	sourceURL     string
	seconds       int64
	nanoseconds   int
	observationID string
}

func prepareObservationCandidates(
	batches []yagocrawlcontract.IngestBatch,
	revisions []*yagocrawlcontract.DocumentRevision,
) ([]observationCandidate, error) {
	candidates := make([]observationCandidate, 0, len(batches))
	identities := make(map[observationIdentity]urlObservationRecord, len(batches))
	for index, batch := range batches {
		fingerprint, data, err := observationFingerprint(batch)
		if err != nil {
			return nil, err
		}
		record := observationRecordWithEncodedBatch(batch, data)
		record.FingerprintVersion = observationFingerprintVersion
		record.Fingerprint = fingerprint
		if revisions != nil {
			record, err = observationRecordWithRevision(record, revisions[index])
		} else {
			record, err = observationRecordWithRevision(record, nil)
		}
		if err != nil {
			return nil, err
		}
		identity := observationIdentity{
			sourceURL: batch.SourceURL, seconds: record.ObservedAt.Unix(),
			nanoseconds: record.ObservedAt.Nanosecond(), observationID: record.ObservationID,
		}
		if previous, found := identities[identity]; found {
			if err := compareObservationEvidence(record, previous); err != nil {
				return nil, err
			}
		}
		identities[identity] = record
		candidates = append(
			candidates,
			observationCandidate{sourceURL: batch.SourceURL, record: record},
		)
	}
	return candidates, nil
}

func observationCandidatesWithRevisions(
	evidence []observationCandidate,
	revisions []*yagocrawlcontract.DocumentRevision,
) ([]observationCandidate, error) {
	candidates := make([]observationCandidate, len(evidence))
	for index, candidate := range evidence {
		record, err := observationRecordWithRevision(candidate.record, revisions[index])
		if err != nil {
			return nil, err
		}
		candidates[index] = observationCandidate{sourceURL: candidate.sourceURL, record: record}
	}
	return candidates, nil
}

func observationRecordWithRevision(
	record urlObservationRecord,
	revision *yagocrawlcontract.DocumentRevision,
) (urlObservationRecord, error) {
	if revision != nil {
		value := *revision
		if !utf8.ValidString(value.ContentHash) {
			return urlObservationRecord{}, errObservationInvalidUTF8
		}
		record.AbsorbedRevision = &value
	}
	if _, err := (urlObservationCodec{}).Encode(record); err != nil {
		return urlObservationRecord{}, fmt.Errorf("encode URL observation: %w", err)
	}
	return record, nil
}

func (h *URLObservationHistory) readObservation(
	ctx context.Context,
	sourceURL string,
) (urlObservationRecord, bool, error) {
	var record urlObservationRecord
	var found bool
	err := h.vault.View(ctx, func(tx *vault.Txn) error {
		var err error
		record, found, err = h.records.Get(tx, observationURLKey(sourceURL))
		if err != nil {
			return fmt.Errorf("read observation record: %w", err)
		}
		return nil
	})
	if err != nil {
		return urlObservationRecord{}, false, fmt.Errorf(
			"read URL observation %q: %w",
			sourceURL,
			err,
		)
	}
	return record, found, nil
}

func (h *URLObservationHistory) observationWrites(
	tx *vault.Txn,
	candidates []observationCandidate,
) ([]observationCandidate, error) {
	writes := make([]observationCandidate, 0, len(candidates))
	latest := make(map[string]urlObservationRecord, len(candidates))
	for _, candidate := range candidates {
		current, found := latest[candidate.sourceURL]
		if !found {
			var err error
			current, found, err = h.records.Get(tx, observationURLKey(candidate.sourceURL))
			if err != nil {
				return nil, fmt.Errorf("read URL observation %q: %w", candidate.sourceURL, err)
			}
		}
		if found {
			comparison := compareObservations(candidate.record, current)
			if comparison < 0 {
				return nil, fmt.Errorf(
					"URL observation %q is no longer current",
					candidate.sourceURL,
				)
			}
			if comparison == 0 {
				if err := compareObservationEvidence(candidate.record, current); err != nil {
					return nil, err
				}
				latest[candidate.sourceURL] = current
				continue
			}
		}
		latest[candidate.sourceURL] = candidate.record
		writes = append(writes, candidate)
	}
	return writes, nil
}

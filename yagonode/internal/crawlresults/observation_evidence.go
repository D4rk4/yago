package crawlresults

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/D4rk4/yago/yagocrawlcontract"
)

const (
	observationFingerprintVersion = 1
	observationFingerprintPrefix  = "yago-observation-v1\x00"
)

var (
	errObservationEvidenceConflict = errors.New(
		"URL observation payload conflicts with retained evidence",
	)
	errObservationEvidenceLegacy      = errors.New("URL observation has no retained evidence")
	errObservationEvidenceUnsupported = errors.New(
		"URL observation evidence version is unsupported",
	)
	errObservationEvidenceMalformed = errors.New("URL observation evidence is malformed")
	errObservationInvalidUTF8       = errors.New("URL observation contains invalid UTF-8")
)

func observationFingerprint(batch yagocrawlcontract.IngestBatch) (string, []byte, error) {
	if !validObservationBatchText(batch) {
		return "", nil, errObservationInvalidUTF8
	}
	data, err := yagocrawlcontract.MarshalIngestBatch(batch)
	if err != nil {
		return "", nil, fmt.Errorf("encode URL observation evidence: %w", err)
	}
	hasher := sha256.New()
	_, _ = hasher.Write([]byte(observationFingerprintPrefix))
	_, _ = hasher.Write(data)
	return hex.EncodeToString(hasher.Sum(nil)), data, nil
}

func compareObservationEvidence(candidate, current urlObservationRecord) error {
	if current.FingerprintVersion == 0 && current.Fingerprint == "" {
		return errObservationEvidenceLegacy
	}
	if current.FingerprintVersion != observationFingerprintVersion {
		return errObservationEvidenceUnsupported
	}
	digest, err := hex.DecodeString(current.Fingerprint)
	if err != nil || len(digest) != sha256.Size ||
		hex.EncodeToString(digest) != current.Fingerprint {
		return errObservationEvidenceMalformed
	}
	if candidate.Fingerprint != current.Fingerprint {
		return errObservationEvidenceConflict
	}
	return nil
}

func validObservationBatchText(batch yagocrawlcontract.IngestBatch) bool {
	if !validObservationStrings(
		batch.SourceURL, batch.RedirectSourceURL, batch.ProfileHandle, batch.ObservationID,
	) ||
		!validObservationDocumentText(batch.Document) {
		return false
	}
	for _, posting := range batch.Postings {
		if !utf8.ValidString(string(posting.WordHash)) ||
			!validObservationProperties(posting.Properties) {
			return false
		}
	}
	for _, metadata := range batch.Metadata {
		if !validObservationProperties(metadata.Properties) {
			return false
		}
	}
	if batch.ResponseValidators != nil && !validObservationStrings(
		batch.ResponseValidators.ETag, batch.ResponseValidators.LastModified,
	) {
		return false
	}
	return batch.NotModified == nil || utf8.ValidString(batch.NotModified.Revision.ContentHash)
}

func validObservationDocumentText(document yagocrawlcontract.DocumentIngest) bool {
	if !validObservationStrings(
		document.CanonicalURL, document.NormalizedURL, document.Title, document.ExtractedText,
		document.RawContentReference, document.Language, document.ContentType, document.FetchStatus,
		document.DateSource, document.ContentHash,
	) || !validObservationStrings(document.Headings...) ||
		!validObservationStrings(document.Outlinks...) ||
		!validObservationStrings(document.SafetyLabels.RatingValues...) ||
		!validObservationProperties(document.Metadata) {
		return false
	}
	for _, anchor := range document.Inlinks {
		if !validObservationStrings(anchor.URL, anchor.Text) {
			return false
		}
	}
	for _, anchor := range document.OutboundAnchors {
		if !validObservationStrings(anchor.TargetURL, anchor.Text) {
			return false
		}
	}
	for _, image := range document.Images {
		if !validObservationStrings(image.URL, image.AltText) {
			return false
		}
	}
	return true
}

func validObservationStrings(values ...string) bool {
	for _, value := range values {
		if !utf8.ValidString(value) {
			return false
		}
	}
	return true
}

func validObservationProperties(properties map[string]string) bool {
	for key, value := range properties {
		if !validObservationStrings(key, value) {
			return false
		}
	}
	return true
}

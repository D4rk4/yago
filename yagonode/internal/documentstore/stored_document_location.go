package documentstore

import (
	"errors"
	"fmt"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type storedDocumentLocation struct {
	admission uint64
}

func (d documentVault) locateStoredDocument(
	tx *vault.Txn,
	normalizedURL string,
) (storedDocumentLocation, bool, error) {
	admission, located, err := d.documentLocations.Get(
		tx,
		vault.Key(normalizedURL),
	)
	if err != nil {
		return storedDocumentLocation{}, false, fmt.Errorf(
			"read document location: %w",
			err,
		)
	}
	if located {
		return storedDocumentLocation{admission: admission}, true, nil
	}
	if d.legacyDocuments.Contains(tx, vault.Key(normalizedURL)) {
		return storedDocumentLocation{}, true, nil
	}

	return storedDocumentLocation{}, false, nil
}

func (d documentVault) readStoredDocument(
	tx *vault.Txn,
	normalizedURL string,
) (Document, storedDocumentLocation, bool, error) {
	return readDocumentAtLocation(
		d, tx, normalizedURL, d.legacyDocuments, d.orderedDocuments,
	)
}

type storedDocumentIdentity interface {
	storedNormalizedURL() string
}

type storedDocumentReader[Record any] interface {
	Get(*vault.Txn, vault.Key) (Record, bool, error)
}

func (document Document) storedNormalizedURL() string {
	return document.NormalizedURL
}

func readDocumentAtLocation[Record storedDocumentIdentity](
	d documentVault,
	tx *vault.Txn,
	normalizedURL string,
	legacyDocuments storedDocumentReader[Record],
	orderedDocuments storedDocumentReader[Record],
) (Record, storedDocumentLocation, bool, error) {
	var zero Record
	location, found, err := d.locateStoredDocument(tx, normalizedURL)
	if err != nil || !found {
		return zero, storedDocumentLocation{}, found, err
	}
	if location.admission == 0 {
		document, present, err := decodedStoredDocument(legacyDocuments.Get(
			tx,
			vault.Key(normalizedURL),
		))
		if err != nil {
			return zero, location, false, fmt.Errorf("read legacy stored document: %w", err)
		}
		if present && document.storedNormalizedURL() != normalizedURL {
			return zero, location, false, nil
		}

		return document, location, present, nil
	}
	key, err := orderedDocumentKey(location.admission, normalizedURL)
	if err != nil {
		return zero, storedDocumentLocation{}, false, fmt.Errorf(
			"resolve ordered document key: %w", err,
		)
	}
	document, present, err := decodedStoredDocument(orderedDocuments.Get(tx, key))
	if err != nil {
		return zero, location, false, fmt.Errorf("read ordered stored document: %w", err)
	}
	if !present || document.storedNormalizedURL() != normalizedURL {
		return zero, location, false, nil
	}

	return document, location, true, nil
}

func decodedStoredDocument[Record any](
	document Record,
	present bool,
	err error,
) (Record, bool, error) {
	if errors.Is(err, vault.ErrCorruptValue) {
		var zero Record
		return zero, false, nil
	}

	return document, present, err
}

func (d documentVault) putStoredDocument(
	tx *vault.Txn,
	location storedDocumentLocation,
	document Document,
) error {
	if location.admission == 0 {
		if err := d.legacyDocuments.Put(
			tx,
			vault.Key(document.NormalizedURL),
			document,
		); err != nil {
			return fmt.Errorf("store legacy document: %w", err)
		}

		return d.storeCurrentInlinkSummary(tx, location, document)
	}
	key, err := orderedDocumentKey(location.admission, document.NormalizedURL)
	if err != nil {
		return fmt.Errorf("resolve ordered document key: %w", err)
	}
	if err := d.orderedDocuments.Put(tx, key, document); err != nil {
		return fmt.Errorf("store ordered document: %w", err)
	}

	return d.storeCurrentInlinkSummary(tx, location, document)
}

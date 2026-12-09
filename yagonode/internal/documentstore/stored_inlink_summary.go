package documentstore

import (
	"fmt"
	"math"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const storedInlinkSummaryBucket vault.Name = "document_inlink_summaries"

type storedInlinkSummary struct {
	Admission        uint64
	DocumentChecksum uint64
	Inlinks          []AnchorText
}

func registerStoredInlinkSummaries(
	v *vault.Vault,
) (*vault.Keyspace[storedInlinkSummary], error) {
	summaries, err := vault.RegisterKeyspace(
		v,
		storedInlinkSummaryBucket,
		vault.JSONCodec[storedInlinkSummary]{},
	)
	if err != nil {
		return nil, fmt.Errorf("register stored inlink summaries: %w", err)
	}

	return summaries, nil
}

func (d documentVault) readStoredDocumentInlinks(
	tx *vault.Txn,
	normalizedURL string,
) (storedDocumentInlinks, *storedInlinkSummary, bool, error) {
	location, located, err := d.locateStoredDocument(tx, normalizedURL)
	if err != nil || !located {
		return storedDocumentInlinks{}, nil, false, err
	}
	checksum, checksummed, err := d.storedDocumentChecksum(tx, normalizedURL, location)
	if err != nil {
		return storedDocumentInlinks{}, nil, false, err
	}
	summary, summarized, err := d.inlinkSummaries.Get(tx, vault.Key(normalizedURL))
	if err == nil && checksummed && summarized && summary.Admission == location.admission &&
		summary.DocumentChecksum == checksum {
		return storedDocumentInlinks{
			NormalizedURL: normalizedURL,
			Inlinks:       summary.Inlinks,
		}, nil, true, nil
	}
	document, found, err := d.readStoredDocumentInlinkProjection(tx, normalizedURL)
	if err != nil || !found {
		return document, nil, found, err
	}

	return document, &storedInlinkSummary{
		Admission:        location.admission,
		DocumentChecksum: checksum,
		Inlinks:          document.Inlinks,
	}, true, nil
}

func (d documentVault) storeCurrentInlinkSummary(
	tx *vault.Txn,
	location storedDocumentLocation,
	document Document,
) error {
	checksum, _, err := d.storedDocumentChecksum(tx, document.NormalizedURL, location)
	if err != nil {
		return err
	}

	return d.storeStoredInlinkSummary(tx, document.NormalizedURL, &storedInlinkSummary{
		Admission:        location.admission,
		DocumentChecksum: checksum,
		Inlinks:          document.Inlinks,
	})
}

func (d documentVault) storedDocumentChecksum(
	tx *vault.Txn,
	normalizedURL string,
	location storedDocumentLocation,
) (uint64, bool, error) {
	if location.admission == 0 {
		checksum, found, err := d.legacyDocuments.ValueChecksum(tx, vault.Key(normalizedURL))
		if err != nil {
			return 0, false, fmt.Errorf("read legacy document checksum: %w", err)
		}

		return checksum, found, nil
	}
	key, err := orderedDocumentKey(location.admission, normalizedURL)
	if err != nil {
		return 0, false, fmt.Errorf("resolve ordered document key: %w", err)
	}
	checksum, found, err := d.orderedDocuments.ValueChecksum(tx, key)
	if err != nil {
		return 0, false, fmt.Errorf("read ordered document checksum: %w", err)
	}

	return checksum, found, nil
}

func (d documentVault) storeStoredInlinkSummary(
	tx *vault.Txn,
	normalizedURL string,
	summary *storedInlinkSummary,
) error {
	if summary == nil {
		return nil
	}
	if err := d.inlinkSummaries.Put(tx, vault.Key(normalizedURL), *summary); err != nil {
		return fmt.Errorf("store inlink summary: %w", err)
	}

	return nil
}

func (d documentVault) deleteStoredInlinkSummary(tx *vault.Txn, normalizedURL string) error {
	if _, err := d.inlinkSummaries.Delete(tx, vault.Key(normalizedURL)); err != nil {
		return fmt.Errorf("delete inlink summary: %w", err)
	}

	return nil
}

func storedInlinkSummaryEncodedBytes(normalizedURL string, summary *storedInlinkSummary) int {
	if summary == nil {
		return 0
	}
	raw, _ := (vault.JSONCodec[storedInlinkSummary]{}).Encode(*summary)

	return len(normalizedURL) + len(raw)
}

func writtenInlinkSummaryEncodedByteCeiling(document Document) int {
	return storedInlinkSummaryEncodedBytes(document.NormalizedURL, &storedInlinkSummary{
		Admission:        math.MaxUint64,
		DocumentChecksum: math.MaxUint64,
		Inlinks:          document.Inlinks,
	})
}

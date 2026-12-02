package documentstore

import (
	"context"
	"fmt"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type SubmittedRevision struct {
	StoredContentHash          string
	StoredExtractionGeneration uint64
	StoredFetchedAt            time.Time
	Stored                     bool
	Unchanged                  bool
}

type ReservedSubmittedRevisionDirectory interface {
	SubmittedReservedRevisions(
		context.Context,
		DocumentLineageReservation,
		[]Document,
	) ([]SubmittedRevision, error)
}

func (d documentVault) SubmittedReservedRevisions(
	ctx context.Context,
	reservation DocumentLineageReservation,
	docs []Document,
) ([]SubmittedRevision, error) {
	submissions, normalizedURLs := normalizedSubmissions(docs)
	if err := d.activeDocumentLineageLease(reservation, normalizedURLs); err != nil {
		return nil, err
	}
	revisions := make([]SubmittedRevision, len(submissions))
	err := d.vault.View(ctx, func(tx *vault.Txn) error {
		for index, submission := range submissions {
			revision, err := d.submittedRevision(tx, submission)
			if err != nil {
				return err
			}
			revisions[index] = revision
		}

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("submitted reserved revisions: %w", err)
	}

	return revisions, nil
}

func (d documentVault) submittedRevision(
	tx *vault.Txn,
	submission Document,
) (SubmittedRevision, error) {
	if submission.NormalizedURL == "" {
		return SubmittedRevision{}, nil
	}
	stored, location, found, err := d.readStoredDocument(tx, submission.NormalizedURL)
	if err != nil || !found {
		return SubmittedRevision{}, err
	}
	submission.ClusterID = stored.ClusterID
	submission.RepresentativeURL = stored.RepresentativeURL
	canonical, err := d.canonicalDocument(tx, submission, map[string]stagedStoredDocument{
		submission.NormalizedURL: {document: stored, location: location},
	})
	if err != nil {
		return SubmittedRevision{}, err
	}

	return SubmittedRevision{
		StoredContentHash:          stored.ContentHash,
		StoredExtractionGeneration: stored.ExtractionGeneration,
		StoredFetchedAt:            stored.FetchedAt,
		Stored:                     true,
		Unchanged:                  canonical.kind == documentRevisionUnchanged,
	}, nil
}

var _ ReservedSubmittedRevisionDirectory = documentVault{}

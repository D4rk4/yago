package yagonode

import (
	"context"
	"fmt"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func scanCorpusSignalDocuments(
	ctx context.Context,
	documents documentstore.StoredDocuments,
	pacing *corpusSignalScanPacing,
	visit func(documentstore.Document) (bool, error),
) error {
	if batches, ok := documents.(documentstore.StoredDocumentBatchReader); ok {
		return scanPacedCorpusSignalBatches(ctx, batches, pacing, visit)
	}
	if err := documents.StoredDocuments(ctx, visit); err != nil {
		return fmt.Errorf("scan corpus documents: %w", err)
	}

	return nil
}

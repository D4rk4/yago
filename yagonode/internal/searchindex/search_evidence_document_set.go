package searchindex

import (
	"context"
	"fmt"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func searchEvidenceDocumentGroups(
	ctx context.Context,
	results []SearchResult,
	directory documentstore.DocumentSetDirectory,
) func(int) (documentstore.Document, bool, error) {
	var documents []documentstore.Document
	var found []bool

	return func(index int) (documentstore.Document, bool, error) {
		position := index % maximumSearchEvidenceResults
		if position == 0 {
			group := results[index:min(index+maximumSearchEvidenceResults, len(results))]
			identities := make([]string, len(group))
			for member, candidate := range group {
				identities[member] = candidate.DocumentID
			}
			var err error
			documents, found, err = directory.Documents(ctx, identities)
			if err != nil {
				return documentstore.Document{}, false, fmt.Errorf(
					"load stored search evidence: %w",
					err,
				)
			}
			if len(documents) != len(group) || len(found) != len(group) {
				return documentstore.Document{}, false, fmt.Errorf(
					"document set results = %d/%d, want %d",
					len(documents),
					len(found),
					len(group),
				)
			}
		}

		return documents[position], found[position], nil
	}
}

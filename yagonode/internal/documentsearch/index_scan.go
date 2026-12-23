package documentsearch

import (
	"context"
	"fmt"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/rwi"
)

func (s searcher) scanTerm(
	ctx context.Context,
	term yagomodel.Hash,
	appearanceCriteria termAppearanceCriteria,
	exhaustive bool,
) ([]termAppearance, int, error) {
	var (
		kept  []termAppearance
		total int
	)
	err := rwi.LendPostings(s.index).ScanWordBorrowed(
		ctx,
		term,
		func(row rwi.ScannedPosting) (bool, error) {
			appearance, matched, err := matchAppearance(ctx, row, appearanceCriteria)
			if !matched {
				return true, err
			}
			total++
			if s.matchesPerTerm > 0 && len(kept) >= s.matchesPerTerm {
				return exhaustive, nil
			}
			if appearance.posting.Properties == nil {
				appearance, _, err = decodeAppearance(ctx, row)
			}
			kept = append(kept, appearance)

			return true, err
		},
	)
	if err != nil {
		return nil, 0, fmt.Errorf("scan word: %w", err)
	}

	return kept, total, nil
}

func (s searcher) excludedDocuments(
	ctx context.Context,
	terms []yagomodel.Hash,
) (map[yagomodel.Hash]struct{}, error) {
	excluded := make(map[yagomodel.Hash]struct{})
	for _, term := range terms {
		err := rwi.LendPostings(s.index).ScanWordBorrowed(
			ctx,
			term,
			func(row rwi.ScannedPosting) (bool, error) {
				document, ok, err := scannedDocument(row)
				if ok {
					excluded[document] = struct{}{}
				}

				return true, err
			},
		)
		if err != nil {
			return nil, fmt.Errorf("scan excluded word: %w", err)
		}
	}

	return excluded, nil
}

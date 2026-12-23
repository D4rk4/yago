package documentsearch

import (
	"context"
	"fmt"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/rwi"
)

func matchAppearance(
	ctx context.Context,
	row rwi.ScannedPosting,
	criteria termAppearanceCriteria,
) (termAppearance, bool, error) {
	borrowed, typed := row.Appearance()
	if !typed {
		appearance, ok, err := decodeAppearance(ctx, row)

		return appearance, ok && criteria.matches(ctx, appearance), err
	}

	filtered := filterAppearance(borrowed, criteria.language)

	return termAppearance{}, criteria.matches(ctx, filtered), nil
}

func filterAppearance(
	borrowed rwi.BorrowedPostingAppearance,
	wantedLanguage string,
) termAppearance {
	location := yagomodel.URLHash(borrowed.URLHash)
	appearance := termAppearance{
		documentIdentifier: location.Hash(),
		documentLocation:   location,
		contentKind:        borrowed.ContentKind,
		contentKindKnown:   borrowed.ContentKindKnown,
		appearanceFlags:    borrowed.Flags,
	}
	if string(borrowed.Language) == wantedLanguage {
		appearance.language = wantedLanguage
	}

	return appearance
}

func decodeAppearance(ctx context.Context, row rwi.ScannedPosting) (termAppearance, bool, error) {
	posting, err := row.Decode()
	if err != nil {
		return termAppearance{}, false, fmt.Errorf("read appearance: %w", err)
	}
	appearance, ok := translateAppearance(ctx, posting)

	return appearance, ok, nil
}

func scannedDocument(row rwi.ScannedPosting) (yagomodel.Hash, bool, error) {
	if borrowed, typed := row.Appearance(); typed {
		return yagomodel.Hash(borrowed.URLHash), true, nil
	}
	posting, err := row.Decode()
	if err != nil {
		return "", false, fmt.Errorf("read document: %w", err)
	}
	location, err := posting.URLHash()

	return location.Hash(), err == nil, nil
}

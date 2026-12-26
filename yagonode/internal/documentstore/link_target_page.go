package documentstore

import (
	"context"
	"fmt"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type LinkTarget struct {
	URL   string
	Links []AnchorText
}

type LinkTargetReader interface {
	LinkTargetsAfter(ctx context.Context, after string, limit int) ([]LinkTarget, error)
}

func (d documentVault) LinkTargetsAfter(
	ctx context.Context,
	after string,
	limit int,
) ([]LinkTarget, error) {
	var page vault.BucketPage
	err := d.vault.View(vault.BackgroundRead(ctx), func(tx *vault.Txn) error {
		var err error
		page, err = tx.ReadBucketPage(inboundAnchorBucket, vault.Key(after), limit)
		if err != nil {
			return fmt.Errorf("read inbound anchor page: %w", err)
		}

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read link targets: %w", err)
	}
	targets := make([]LinkTarget, 0, len(page.Entries))
	for _, entry := range page.Entries {
		links, err := (anchorJSONCodec[[]AnchorText]{}).Decode(entry.Value)
		if err != nil {
			links = nil
		}
		targets = append(targets, LinkTarget{URL: string(entry.Key), Links: links})
	}

	return targets, nil
}

var _ LinkTargetReader = documentVault{}

package rwi

import (
	"context"
	"fmt"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type PostingRevisionReceiver interface {
	ReceiveRevision(
		ctx context.Context,
		entries []yagomodel.RWIPosting,
		dropStale func(*vault.Txn) error,
	) (Receipt, error)
}

func (i postingIntake) Receive(
	ctx context.Context,
	entries []yagomodel.RWIPosting,
) (Receipt, error) {
	return i.ReceiveRevision(ctx, entries, func(*vault.Txn) error { return nil })
}

func (i postingIntake) ReceiveRevision(
	ctx context.Context,
	entries []yagomodel.RWIPosting,
	dropStale func(*vault.Txn) error,
) (Receipt, error) {
	if len(entries) == 0 {
		return Receipt{}, nil
	}
	busy, err := i.storageAtCapacity(ctx)
	if err != nil {
		return Receipt{}, err
	}
	if busy {
		return i.busyReceipt(), nil
	}

	i.warmPostingPages(ctx, entries)
	referenced, busy, err := i.storeEntries(ctx, entries, dropStale)
	if err != nil {
		return Receipt{}, err
	}
	if busy {
		return i.busyReceipt(), nil
	}

	unknown, err := i.urls.MissingURLs(ctx, referenced)
	if err != nil {
		return Receipt{}, fmt.Errorf("missing urls: %w", err)
	}

	return Receipt{UnknownURL: unknown}, nil
}

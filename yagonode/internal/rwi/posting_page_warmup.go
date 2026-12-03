package rwi

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const (
	postingPageWarmupReaders       = 8
	postingPageWarmupFailedMessage = "rwi posting page warmup failed"
)

func (i postingIntake) warmPostingPages(ctx context.Context, entries []yagomodel.RWIPosting) {
	readers := min(postingPageWarmupReaders, len(entries))
	var finished sync.WaitGroup
	for reader := range readers {
		finished.Add(1)
		go func() {
			defer finished.Done()
			i.warmPostingStride(ctx, entries, reader, readers)
		}()
	}
	finished.Wait()
}

func (i postingIntake) warmPostingStride(
	ctx context.Context,
	entries []yagomodel.RWIPosting,
	reader, readers int,
) {
	for position := reader; position < len(entries); position += readers {
		if ctx.Err() != nil {
			return
		}
		entry := entries[position]
		urlHash, err := entry.URLHash()
		if err != nil {
			continue
		}
		err = i.vault.View(vault.BackgroundRead(ctx), func(tx *vault.Txn) error {
			i.postings.Contains(tx, postingKey(entry.WordHash, urlHash.Hash()))
			return nil
		})
		if err != nil {
			if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
				slog.WarnContext(ctx, postingPageWarmupFailedMessage, slog.Any("error", err))
			}
			return
		}
	}
}

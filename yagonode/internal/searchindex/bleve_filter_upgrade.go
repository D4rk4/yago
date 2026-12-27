package searchindex

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/blevesearch/bleve/v2"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const (
	bleveFilterUpgradePause             = 100 * time.Millisecond
	bleveFilterUpgradeStoragePause      = time.Minute
	bleveFilterUpgradePageDocuments     = 1024
	bleveFilterUpgradeFailedMessage     = "bleve filter upgrade stopped"
	bleveFilterUpgradePressureMessage   = "bleve filter upgrade paused for storage"
	bleveFilterUpgradeResumedMessage    = "bleve filter upgrade resumed"
	bleveFilterUpgradeCompletedMessage  = "bleve filter upgrade completed"
	bleveFilterUpgradeUnreadableMessage = "bleve filter upgrade retained unreadable documents"
)

func (b *BleveDiskIndex) startBleveFilterUpgrade(admission BleveRebuildGrowthAdmission) {
	ctx, cancel := context.WithCancel(context.Background())
	b.filterUpgradeCancel = cancel
	b.filterUpgradeDone = make(chan struct{})
	go func() {
		defer close(b.filterUpgradeDone)
		started := time.Now()
		complete, err := b.bleveFilterUpgradeComplete(ctx)
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				slog.WarnContext(ctx, bleveFilterUpgradeFailedMessage, slog.Any("error", err))
			}
			return
		}
		if complete {
			return
		}
		upgraded, err := b.upgradeBleveFilters(ctx, admission, bleveFilterUpgradeStoragePause)
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				slog.WarnContext(ctx, bleveFilterUpgradeFailedMessage, slog.Any("error", err))
			}
			return
		}
		slog.DebugContext(
			ctx,
			bleveFilterUpgradeCompletedMessage,
			slog.Int(
				"documents",
				upgraded,
			),
			slog.Int64("durationMilliseconds", time.Since(started).Milliseconds()),
		)
	}()
}

func (b *BleveDiskIndex) bleveFilterUpgradeComplete(ctx context.Context) (bool, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, shard := range b.shards {
		if err := ctx.Err(); err != nil {
			return false, fmt.Errorf("filter upgrade context: %w", err)
		}
		advanced, err := shard.Advanced()
		if err != nil {
			return false, fmt.Errorf("open filter upgrade index: %w", err)
		}
		reader, err := advanced.Reader()
		if err != nil {
			return false, fmt.Errorf("open filter upgrade reader: %w", err)
		}
		complete, readErr := bleveFilterSchemaComplete(ctx, reader)
		if err := errors.Join(readErr, reader.Close()); err != nil {
			return false, fmt.Errorf("check filter upgrade: %w", err)
		}
		if !complete {
			return false, nil
		}
	}
	return true, nil
}

func (b *BleveDiskIndex) upgradeBleveFilters(
	ctx context.Context,
	admission BleveRebuildGrowthAdmission,
	storagePause time.Duration,
) (int, error) {
	upgraded := 0
	unreadable := 0
	defer func() {
		if unreadable > 0 {
			slog.WarnContext(
				ctx,
				bleveFilterUpgradeUnreadableMessage,
				slog.Int("documents", unreadable),
			)
		}
	}()
	var after []string
	for {
		ids, err := b.bleveFilterUpgradePage(ctx, after)
		if err != nil {
			return upgraded, err
		}
		if len(ids) == 0 {
			return upgraded, nil
		}
		for start := 0; start < len(ids); start += bleveRebuildBatchDocuments {
			if err := waitBleveFilterStorage(ctx, admission, storagePause); err != nil {
				return upgraded, err
			}
			end := min(start+bleveRebuildBatchDocuments, len(ids))
			written, skipped, err := b.upgradeBleveFilterBatch(ctx, ids[start:end])
			unreadable += skipped
			if err != nil {
				return upgraded, err
			}
			upgraded += written
			if err := waitBleveFilterUpgrade(ctx, bleveFilterUpgradePause); err != nil {
				return upgraded, err
			}
		}
		after = []string{ids[len(ids)-1]}
	}
}

func (b *BleveDiskIndex) bleveFilterUpgradePage(
	ctx context.Context,
	after []string,
) ([]string, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return nil, fmt.Errorf("search index closed")
	}
	missing := bleve.NewBooleanQuery()
	missing.AddMustNot(bleveFilterTerm(bleveFilterSchemaField, bleveFilterSchema))
	request := bleve.NewSearchRequest(missing)
	request.Size = bleveFilterUpgradePageDocuments
	request.Score = bleve.ScoreNone
	request.SortBy([]string{"_id"})
	request.SetSearchAfter(after)
	page, err := b.readSearchPage(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("read filter upgrade page: %w", err)
	}
	if err := bleveSearchCompletionError(ctx, page); err != nil {
		return nil, fmt.Errorf("read filter upgrade page: %w", err)
	}
	ids := make([]string, len(page.Hits))
	for position, hit := range page.Hits {
		ids[position] = hit.ID
	}
	return ids, nil
}

func waitBleveFilterStorage(
	ctx context.Context,
	admission BleveRebuildGrowthAdmission,
	pause time.Duration,
) error {
	if admission == nil {
		return nil
	}
	paused := false
	for {
		if err := admission.CheckGrowth(); err == nil {
			if paused {
				slog.DebugContext(ctx, bleveFilterUpgradeResumedMessage)
			}
			return nil
		} else if !paused {
			slog.WarnContext(ctx, bleveFilterUpgradePressureMessage, slog.Any("error", err))
			paused = true
		}
		if err := waitBleveFilterUpgrade(ctx, pause); err != nil {
			return err
		}
	}
}

func waitBleveFilterUpgrade(ctx context.Context, pause time.Duration) error {
	timer := time.NewTimer(pause)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("filter upgrade context: %w", ctx.Err())
	case <-timer.C:
		return nil
	}
}

type bleveFilterUpgradeDocument struct {
	id       string
	document documentstore.Document
	found    bool
}

func (b *BleveDiskIndex) upgradeBleveFilterBatch(
	ctx context.Context,
	ids []string,
) (int, int, error) {
	documents := make([]bleveFilterUpgradeDocument, 0, len(ids))
	unreadable := 0
	for _, id := range ids {
		doc, found, err := b.documents.Document(ctx, id)
		if cause := context.Cause(ctx); cause != nil {
			return 0, unreadable, fmt.Errorf("filter upgrade context: %w", cause)
		}
		if errors.Is(err, vault.ErrCorruptValue) {
			unreadable++
			continue
		}
		if err != nil {
			return 0, unreadable, fmt.Errorf("read stored document: %w", err)
		}
		if !found {
			if b.documentPresence == nil {
				unreadable++
				continue
			}
			present, err := b.documentPresence.DocumentExists(ctx, id)
			if cause := context.Cause(ctx); cause != nil {
				return 0, unreadable, fmt.Errorf("filter upgrade context: %w", cause)
			}
			if err != nil {
				return 0, unreadable, fmt.Errorf("check stored document presence: %w", err)
			}
			if present {
				unreadable++
				continue
			}
		}
		documents = append(
			documents,
			bleveFilterUpgradeDocument{id: id, document: doc, found: found},
		)
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return 0, unreadable, fmt.Errorf("search index closed")
	}
	b.mutationMu.Lock()
	defer b.mutationMu.Unlock()
	missing, err := b.bleveFilterUpgradeMissing(ctx, ids)
	if err != nil {
		return 0, unreadable, err
	}
	batches := make([]*bleve.Batch, len(b.shards))
	written := 0
	for _, stored := range documents {
		if !missing[stored.id] {
			continue
		}
		number := diskShardNumber(b.shards, stored.id)
		shard := b.shards[number]
		batch := batches[number]
		if batch == nil {
			batch = shard.NewBatch()
			batches[number] = batch
		}
		if !stored.found {
			batch.Delete(stored.id)
			written++
			continue
		}
		indexed, err := newBleveFilterDocument(stored.document)
		if err != nil {
			return 0, unreadable, fmt.Errorf("prepare filter upgrade document: %w", err)
		}
		if err := stageBleveFilterDocument(
			batch,
			shard,
			stored.id,
			indexed,
			stored.document,
		); err != nil {
			return 0, unreadable, fmt.Errorf("stage filter upgrade document: %w", err)
		}
		written++
	}
	if err := ctx.Err(); err != nil {
		return 0, unreadable, fmt.Errorf("filter upgrade context: %w", err)
	}
	if written == 0 {
		return 0, unreadable, nil
	}
	b.recordWriteAttempt()
	err = commitBleveShardBatches(b.shards, batches)
	b.unconfirmedWrites.recordBatches(batches, err)
	if err != nil {
		return 0, unreadable, fmt.Errorf("commit filter upgrade: %w", err)
	}
	b.markUpdated()
	return written, unreadable, nil
}

func (b *BleveDiskIndex) bleveFilterUpgradeMissing(
	ctx context.Context,
	ids []string,
) (map[string]bool, error) {
	query := bleve.NewBooleanQuery()
	query.AddMust(bleve.NewDocIDQuery(ids))
	query.AddMustNot(bleveFilterTerm(bleveFilterSchemaField, bleveFilterSchema))
	request := bleve.NewSearchRequest(query)
	request.Size = len(ids)
	request.Score = bleve.ScoreNone
	page, err := b.readSearchPage(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("check filter upgrade entries: %w", err)
	}
	if err := bleveSearchCompletionError(ctx, page); err != nil {
		return nil, fmt.Errorf("check filter upgrade entries: %w", err)
	}
	missing := make(map[string]bool, len(page.Hits))
	for _, hit := range page.Hits {
		missing[hit.ID] = true
	}
	return missing, nil
}

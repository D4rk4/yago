package searchindex

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/blevesearch/bleve/v2"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

const (
	bleveFilterUpgradePause             = 100 * time.Millisecond
	bleveFilterUpgradeStoragePause      = time.Minute
	bleveFilterUpgradePageDocuments     = 1024
	bleveFilterUpgradeBatchDocuments    = 128
	bleveFilterUpgradeBatchTextBytes    = 4 << 20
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
		groups := make([][]string, len(b.shards))
		for _, id := range ids {
			number := diskShardNumber(b.shards, id)
			groups[number] = append(groups[number], id)
		}
		for _, group := range groups {
			written, skipped, err := b.upgradeBleveFilterGroup(ctx, group, admission, storagePause)
			upgraded += written
			unreadable += skipped
			if err != nil {
				return upgraded, err
			}
		}
		after = []string{ids[len(ids)-1]}
	}
}

func (b *BleveDiskIndex) upgradeBleveFilterGroup(
	ctx context.Context,
	ids []string,
	admission BleveRebuildGrowthAdmission,
	storagePause time.Duration,
) (int, int, error) {
	upgraded, unreadable := 0, 0
	var documents []bleveFilterUpgradeDocument
	textBytes := 0
	flush := func(required bool) error {
		if !required || len(documents) == 0 {
			return nil
		}
		written, skipped, err := b.upgradeBleveFilterBatch(ctx, documents, admission, storagePause)
		unreadable += skipped
		upgraded += written
		documents = nil
		textBytes = 0
		return err
	}
	for _, id := range ids {
		if err := flush(bleveFilterUpgradeBatchFull(len(documents), textBytes)); err != nil {
			return upgraded, unreadable, err
		}
		document, skip, err := b.readBleveFilterUpgradeDocument(ctx, id)
		if err != nil {
			return upgraded, unreadable, err
		}
		if skip {
			unreadable++
			continue
		}
		size := len(document.document.ExtractedText)
		if err := flush(size > bleveFilterUpgradeBatchTextBytes-textBytes); err != nil {
			return upgraded, unreadable, err
		}
		documents = append(documents, document)
		textBytes += size
	}
	if err := flush(true); err != nil {
		return upgraded, unreadable, err
	}
	return upgraded, unreadable, nil
}

func (b *BleveDiskIndex) upgradeBleveFilterBatch(
	ctx context.Context,
	documents []bleveFilterUpgradeDocument,
	admission BleveRebuildGrowthAdmission,
	storagePause time.Duration,
) (int, int, error) {
	if err := waitBleveFilterStorage(ctx, admission, storagePause); err != nil {
		return 0, 0, err
	}
	started := time.Now()
	written, skipped, err := b.commitBleveFilterUpgrade(ctx, documents)
	batchDuration := time.Since(started)
	if err != nil {
		return 0, skipped, err
	}
	return written, skipped, waitBleveFilterUpgrade(
		ctx,
		bleveFilterUpgradePauseForBatch(batchDuration),
	)
}

func bleveFilterUpgradePauseForBatch(duration time.Duration) time.Duration {
	return max(bleveFilterUpgradePause, duration)
}

func bleveFilterUpgradeBatchFull(documents, textBytes int) bool {
	return documents == bleveFilterUpgradeBatchDocuments ||
		(documents > 0 && textBytes >= bleveFilterUpgradeBatchTextBytes)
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
	id             string
	document       documentstore.Document
	indexed        bleveDocument
	preparationErr error
	found          bool
}

func (b *BleveDiskIndex) readBleveFilterUpgradeDocument(
	ctx context.Context,
	id string,
) (bleveFilterUpgradeDocument, bool, error) {
	doc, found, err := b.documents.Document(ctx, id)
	if cause := context.Cause(ctx); cause != nil {
		return bleveFilterUpgradeDocument{}, false, fmt.Errorf("filter upgrade context: %w", cause)
	}
	if errors.Is(err, documentstore.ErrCorruptRecord) {
		return bleveFilterUpgradeDocument{}, true, nil
	}
	if err != nil {
		return bleveFilterUpgradeDocument{}, false, fmt.Errorf("read stored document: %w", err)
	}
	if !found {
		if b.documentPresence == nil {
			return bleveFilterUpgradeDocument{}, true, nil
		}
		present, err := b.documentPresence.DocumentExists(ctx, id)
		if cause := context.Cause(ctx); cause != nil {
			return bleveFilterUpgradeDocument{}, false, fmt.Errorf(
				"filter upgrade context: %w",
				cause,
			)
		}
		if err != nil {
			return bleveFilterUpgradeDocument{}, false, fmt.Errorf(
				"check stored document presence: %w",
				err,
			)
		}
		if present {
			return bleveFilterUpgradeDocument{}, true, nil
		}
	}
	stored := bleveFilterUpgradeDocument{id: id, document: doc, found: found}
	if found {
		stored.indexed, stored.preparationErr = newBleveFilterDocument(doc)
	}
	return stored, false, nil
}

func (b *BleveDiskIndex) commitBleveFilterUpgrade(
	ctx context.Context,
	documents []bleveFilterUpgradeDocument,
) (int, int, error) {
	ids := make([]string, len(documents))
	for position, document := range documents {
		ids[position] = document.id
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return 0, 0, fmt.Errorf("search index closed")
	}
	b.mutationMu.Lock()
	defer b.mutationMu.Unlock()
	missing, err := b.bleveFilterUpgradeMissing(ctx, ids)
	if err != nil {
		return 0, 0, err
	}
	batches, written, skipped, err := b.stageBleveFilterUpgradeDocuments(documents, missing)
	if err != nil {
		return 0, skipped, err
	}
	if err := ctx.Err(); err != nil {
		return 0, skipped, fmt.Errorf("filter upgrade context: %w", err)
	}
	if written == 0 {
		return 0, skipped, nil
	}
	defer b.recordWrite()
	err = commitBleveShardBatches(b.shards, batches)
	b.unconfirmedWrites.recordBatches(batches, err)
	if err != nil {
		return 0, skipped, fmt.Errorf("commit filter upgrade: %w", err)
	}
	b.markUpdated()
	return written, skipped, nil
}

func (b *BleveDiskIndex) stageBleveFilterUpgradeDocuments(
	documents []bleveFilterUpgradeDocument,
	missing map[string]bool,
) ([]*bleve.Batch, int, int, error) {
	batches := make([]*bleve.Batch, len(b.shards))
	written, skipped := 0, 0
	for _, stored := range documents {
		if !missing[stored.id] {
			continue
		}
		if stored.preparationErr != nil {
			skipped++
			continue
		}
		if err := b.stageBleveFilterUpgrade(batches, stored); err != nil {
			return nil, 0, skipped, err
		}
		written++
	}
	return batches, written, skipped, nil
}

func (b *BleveDiskIndex) stageBleveFilterUpgrade(
	batches []*bleve.Batch,
	stored bleveFilterUpgradeDocument,
) error {
	number := diskShardNumber(b.shards, stored.id)
	shard := b.shards[number]
	batch := batches[number]
	if batch == nil {
		batch = shard.NewBatch()
		batches[number] = batch
	}
	if !stored.found {
		batch.Delete(stored.id)
		return nil
	}
	if err := stageBleveFilterDocument(
		batch, shard, stored.id, stored.indexed, stored.document,
	); err != nil {
		return fmt.Errorf("stage filter upgrade document: %w", err)
	}
	return nil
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

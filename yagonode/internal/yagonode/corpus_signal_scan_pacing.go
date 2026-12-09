package yagonode

import (
	"context"
	"fmt"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

const (
	corpusSignalScanBatchSize = 16
	corpusSignalScanWorkSlice = 100 * time.Millisecond
)

var waitCorpusSignalScanRest = func(ctx context.Context, rest time.Duration) error {
	timer := time.NewTimer(rest)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("corpus signal scan rest: %w", ctx.Err())
	case <-timer.C:
		return nil
	}
}

type corpusSignalScanPacing struct {
	readTime   func() time.Time
	sliceStart time.Time
	rested     time.Duration
}

func newCorpusSignalScanPacing(readTime func() time.Time) *corpusSignalScanPacing {
	return &corpusSignalScanPacing{readTime: readTime, sliceStart: readTime()}
}

func scanPacedCorpusSignalBatches(
	ctx context.Context,
	reader documentstore.StoredDocumentBatchReader,
	pacing *corpusSignalScanPacing,
	visit func(documentstore.Document) (bool, error),
) error {
	continuation := ""
	for {
		batch, err := reader.ReadStoredDocumentBatch(ctx, continuation, corpusSignalScanBatchSize)
		if err != nil {
			return fmt.Errorf("read corpus document batch: %w", err)
		}
		for _, document := range batch.Documents {
			keep, err := visit(document)
			if err != nil || !keep {
				return err
			}
		}
		if batch.Complete {
			return nil
		}
		if err := pacing.restAfterWorkSlice(ctx); err != nil {
			return err
		}
		continuation = batch.Continuation
	}
}

func (p *corpusSignalScanPacing) restAfterWorkSlice(ctx context.Context) error {
	worked := p.readTime().Sub(p.sliceStart)
	if worked < corpusSignalScanWorkSlice {
		return nil
	}
	if err := waitCorpusSignalScanRest(ctx, worked); err != nil {
		return err
	}
	p.rested += worked
	p.sliceStart = p.readTime()

	return nil
}

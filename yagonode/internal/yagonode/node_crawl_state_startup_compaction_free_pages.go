package yagonode

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/D4rk4/yago/yagonode/internal/boltvault"
)

const (
	crawlStateMostlyFreeMinimumBytes   = int64(64) << 20
	crawlStateMostlyFreeMinimumShare   = 0.5
	msgCrawlStateFreePageMeasureFailed = "node crawl state free page measure failed"
)

func (compaction crawlStateCompaction) due(maximumBytes int64) bool {
	return compaction.beforeBytes >= maximumBytes ||
		compaction.beforeBytes >= crawlStateMostlyFreeMinimumBytes &&
			compaction.freePageShare >= crawlStateMostlyFreeMinimumShare
}

func crawlStateFreePageShare(
	path string,
	fileBytes int64,
	maximumBytes int64,
	measureFreePageBytes func(string) (int64, error),
) (float64, bool) {
	if fileBytes < crawlStateMostlyFreeMinimumBytes || fileBytes >= maximumBytes {
		return 0, false
	}
	freeBytes, err := measureFreePageBytes(path)
	if err != nil {
		slog.WarnContext(
			context.Background(),
			msgCrawlStateFreePageMeasureFailed,
			slog.String("path", path),
			slog.Any("error", err),
		)

		return 0, true
	}

	return float64(freeBytes) / float64(fileBytes), true
}

func measureCrawlRuntimeStateFreePageBytes(path string) (int64, error) {
	freeBytes, err := boltvault.MeasureFreePageBytes(path, crawlRuntimeStateOpenTimeout)
	if err != nil {
		return 0, fmt.Errorf("measure crawl state free pages: %w", err)
	}

	return freeBytes, nil
}

package searchindex

import (
	"context"
	"log/slog"

	"github.com/D4rk4/yago/yagonode/internal/tracectx"
)

const searchEvidenceCoverageMessage = "search evidence candidate counts"

func logSearchEvidenceCoverage(ctx context.Context, candidates, inspected, admitted int) {
	uninspected := candidates - inspected
	level := slog.LevelDebug
	if admitted == 0 && uninspected > 0 {
		level = slog.LevelWarn
	}
	slog.LogAttrs(ctx, level, searchEvidenceCoverageMessage,
		slog.Int("candidates", candidates),
		slog.Int("inspected", inspected),
		slog.Int("admitted", admitted),
		slog.Int("uninspected", uninspected),
		tracectx.ServerSpanAttribute(ctx),
	)
}

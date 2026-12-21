package snippetfetch

import (
	"context"
	"log/slog"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/tracectx"
)

const remoteRowsDiscardedMessage = "remote result rows discarded"

func logRemoteRowsDiscarded(ctx context.Context, results []searchcore.Result, discarded int) {
	if discarded == 0 {
		return
	}
	remoteRows := 0
	for _, result := range results {
		if result.Source == searchcore.SourceRemote {
			remoteRows++
		}
	}
	level := slog.LevelDebug
	if discarded == remoteRows {
		level = slog.LevelWarn
	}
	slog.Default().LogAttrs(
		ctx,
		level,
		remoteRowsDiscardedMessage,
		slog.Int("remoteRows", remoteRows),
		slog.Int("discardedRows", discarded),
		slog.Bool("searchStopped", ctx.Err() != nil),
		tracectx.ServerSpanAttribute(ctx),
	)
}

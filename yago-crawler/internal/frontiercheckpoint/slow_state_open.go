package frontiercheckpoint

import (
	"context"
	"log/slog"
	"time"
)

const (
	frontierStateSlowOpenThreshold = 10 * time.Second
	msgStateOpenSlow               = "crawler frontier state opened slowly"
)

var frontierStateOpenClock = time.Now

func reportSlowFrontierStateOpen(path string, startedAt time.Time) {
	elapsed := frontierStateOpenClock().Sub(startedAt)
	if elapsed <= frontierStateSlowOpenThreshold {
		return
	}
	slog.WarnContext(
		context.Background(),
		msgStateOpenSlow,
		slog.String("path", path),
		slog.Int64("elapsedMs", elapsed.Milliseconds()),
	)
}

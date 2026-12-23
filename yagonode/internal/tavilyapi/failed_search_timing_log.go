package tavilyapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/tracectx"
)

const failedSearchTimingMessage = "failed search timing"

type timedSearchResponse struct {
	http.ResponseWriter
	now              func() time.Time
	arrived          time.Time
	pipelineStarted  time.Time
	pipelineFinished time.Time
	status           int
}

func timeSearchResponse(w http.ResponseWriter, now func() time.Time) *timedSearchResponse {
	return &timedSearchResponse{ResponseWriter: w, now: now, arrived: now()}
}

func (t *timedSearchResponse) WriteHeader(status int) {
	t.status = status
	t.ResponseWriter.WriteHeader(status)
}

func (t *timedSearchResponse) startPipeline() time.Time {
	t.pipelineStarted = t.now()

	return t.pipelineStarted
}

func (t *timedSearchResponse) finishPipeline() {
	t.pipelineFinished = t.now()
}

func (t *timedSearchResponse) logFailedSearch(ctx context.Context) {
	if t.status != http.StatusConflict && t.status < http.StatusInternalServerError {
		return
	}
	finished := t.now()
	beforePipeline, pipeline := finished.Sub(t.arrived), time.Duration(0)
	if !t.pipelineStarted.IsZero() {
		beforePipeline = t.pipelineStarted.Sub(t.arrived)
		pipeline = t.pipelineFinished.Sub(t.pipelineStarted)
	}
	slog.LogAttrs(ctx, slog.LevelWarn, failedSearchTimingMessage,
		slog.Int("status", t.status),
		slog.Int64("beforePipelineMilliseconds", beforePipeline.Milliseconds()),
		slog.Int64("pipelineMilliseconds", pipeline.Milliseconds()),
		slog.Int64("durationMilliseconds", finished.Sub(t.arrived).Milliseconds()),
		tracectx.ServerSpanAttribute(ctx),
	)
}

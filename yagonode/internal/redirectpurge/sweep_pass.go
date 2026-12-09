package redirectpurge

import (
	"context"
	"log/slog"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

const (
	sweepBatchSize               = documentstore.MaximumStoredDocumentBatchSize
	sweepCheckpointBatchInterval = 10
)

const (
	messageSweepAlreadyComplete = "redirect purge already complete"
	messageSweepCheckpointLoad  = "redirect purge: checkpoint load failed"
	messageSweepCheckpointWrite = "redirect purge: checkpoint write failed"
	messageSweepScanFailed      = "redirect purge: corpus scan failed"
	messageSweepHashFailed      = "redirect purge: url hash failed"
	messageSweepLineageFailed   = "redirect purge: document lineage failed"
	messageSweepComplete        = "redirect purge complete"
)

type sweepPass struct {
	found   int
	removed int
	failed  int
}

func (s *Sweeper) Run(ctx context.Context) {
	if s == nil {
		return
	}
	continuation, pending := s.resumePosition(ctx)
	if pending {
		s.sweep(ctx, continuation)
	}
}

func (s *Sweeper) resumePosition(ctx context.Context) (string, bool) {
	checkpoint, found, err := s.checkpoints.Load(ctx)
	if err != nil {
		slog.WarnContext(ctx, messageSweepCheckpointLoad, slog.Any("error", err))

		return "", false
	}
	if !found || checkpoint.RuleVersion != PurgeRuleVersion {
		return "", true
	}
	if checkpoint.Complete {
		slog.DebugContext(ctx, messageSweepAlreadyComplete,
			slog.Int("ruleVersion", checkpoint.RuleVersion))

		return "", false
	}

	return checkpoint.Continuation, true
}

func (s *Sweeper) sweep(ctx context.Context, continuation string) {
	var pass sweepPass
	for batches := 1; ; batches++ {
		batch, err := s.batches.ReadStoredDocumentBatch(ctx, continuation, sweepBatchSize)
		if err != nil {
			s.abandon(ctx, err)

			return
		}
		if !s.purgeDocuments(ctx, batch.Documents, &pass) {
			return
		}
		if batch.Complete {
			s.finish(ctx, pass)

			return
		}
		continuation = batch.Continuation
		if batches%sweepCheckpointBatchInterval == 0 && pass.failed == 0 {
			s.record(ctx, SweepCheckpoint{
				RuleVersion:  PurgeRuleVersion,
				Continuation: continuation,
			})
		}
	}
}

func (s *Sweeper) purgeDocuments(
	ctx context.Context,
	documents []documentstore.Document,
	pass *sweepPass,
) bool {
	for _, document := range documents {
		if ctx.Err() != nil {
			return false
		}
		if !IsTrackingRedirect(document.NormalizedURL) &&
			!IsTrackingRedirect(document.CanonicalURL) {
			continue
		}
		pass.found++
		s.purgeDocument(ctx, document.NormalizedURL, pass)
	}

	return ctx.Err() == nil
}

func (s *Sweeper) purgeDocument(ctx context.Context, documentURL string, pass *sweepPass) {
	hash, err := s.hashURL(documentURL)
	if err != nil {
		slog.WarnContext(ctx, messageSweepHashFailed,
			slog.String("url", documentURL), slog.Any("error", err))

		return
	}
	if err := s.purge(ctx, []string{documentURL}, []yagomodel.Hash{hash.Hash()}); err != nil {
		pass.failed++
		slog.WarnContext(ctx, messageSweepLineageFailed,
			slog.String("url", documentURL), slog.Any("error", err))

		return
	}
	pass.removed++
}

func (s *Sweeper) abandon(ctx context.Context, err error) {
	if ctx.Err() != nil {
		return
	}
	slog.WarnContext(ctx, messageSweepScanFailed, slog.Any("error", err))
	s.record(ctx, SweepCheckpoint{RuleVersion: PurgeRuleVersion})
}

func (s *Sweeper) finish(ctx context.Context, pass sweepPass) {
	if pass.found > 0 {
		slog.InfoContext(ctx, messageSweepComplete,
			slog.Int("found", pass.found), slog.Int("removed", pass.removed))
	}
	if pass.failed == 0 {
		s.record(ctx, SweepCheckpoint{RuleVersion: PurgeRuleVersion, Complete: true})
	}
}

func (s *Sweeper) record(ctx context.Context, checkpoint SweepCheckpoint) {
	if err := s.checkpoints.Replace(ctx, checkpoint); err != nil {
		slog.WarnContext(ctx, messageSweepCheckpointWrite, slog.Any("error", err))
	}
}

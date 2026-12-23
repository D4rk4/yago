package frontier_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/D4rk4/yago/yago-crawler/internal/frontier"
	"github.com/D4rk4/yago/yago-crawler/internal/frontiercheckpoint"
	"github.com/D4rk4/yago/yagocrawlcontract"
)

type interruptedAfterRunDeletionMark struct {
	context.Context
	checks int
}

func (interrupted *interruptedAfterRunDeletionMark) Err() error {
	interrupted.checks++
	if interrupted.checks == 1 {
		return nil
	}

	return context.Canceled
}

func interruptedDeletionLedger(
	t *testing.T,
	provenance []byte,
	identity []byte,
) *frontiercheckpoint.FrontierCheckpoint {
	t.Helper()
	checkpoint, err := frontiercheckpoint.Open(filepath.Join(t.TempDir(), "frontier-v1.db"))
	if err != nil {
		t.Fatalf("open checkpoint: %v", err)
	}
	t.Cleanup(func() { _ = checkpoint.Close() })
	if err := checkpoint.Begin(
		t.Context(),
		provenance,
		identity,
		yagocrawlcontract.CrawlOrderPriorityNormal,
	); err != nil {
		t.Fatalf("begin run: %v", err)
	}
	err = checkpoint.Delete(&interruptedAfterRunDeletionMark{Context: t.Context()}, provenance)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted deletion = %v", err)
	}

	return checkpoint
}

func TestRecoveryReportsDeletingRunWithoutCheckpointFailure(t *testing.T) {
	provenance := []byte("deleting-run")
	identity := []byte(fmt.Sprintf("%032d", 1))
	runs := frontier.NewFrontier(
		1,
		nil,
		frontier.WithCheckpoint(interruptedDeletionLedger(t, provenance, identity)),
		frontier.WithCheckpointFailureShutdown(func() { t.Error("shutdown callback ran") }),
	)

	recovery, err := runs.Recovery(t.Context(), provenance, identity)

	if err != nil || recovery != (frontier.RunRecovery{Deleting: true}) {
		t.Fatalf("recovery = %+v, %v", recovery, err)
	}
	if failure := runs.CheckpointFailure(); failure != nil {
		t.Fatalf("checkpoint failure = %v, want none", failure)
	}
}

func TestRecoveryKeepsOtherCheckpointFailuresFatalDuringDeletion(t *testing.T) {
	provenance := []byte("deleting-run")
	identity := []byte(fmt.Sprintf("%032d", 1))
	for _, scenario := range []struct {
		name     string
		identity []byte
		closed   bool
		want     error
	}{
		{
			name:     "deleting run of another order",
			identity: []byte(fmt.Sprintf("%032d", 2)),
			want:     frontiercheckpoint.ErrProvenanceCollision,
		},
		{name: "closed database", identity: identity, closed: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			checkpoint := interruptedDeletionLedger(t, provenance, identity)
			if scenario.closed {
				if err := checkpoint.Close(); err != nil {
					t.Fatalf("close checkpoint: %v", err)
				}
			}
			shutdowns := 0
			runs := frontier.NewFrontier(
				1,
				nil,
				frontier.WithCheckpoint(checkpoint),
				frontier.WithCheckpointFailureShutdown(func() { shutdowns++ }),
			)

			recovery, err := runs.Recovery(t.Context(), provenance, scenario.identity)

			if err == nil || scenario.want != nil && !errors.Is(err, scenario.want) {
				t.Fatalf("recovery error = %v", err)
			}
			if recovery != (frontier.RunRecovery{}) || shutdowns != 1 {
				t.Fatalf("recovery = %+v, shutdowns = %d", recovery, shutdowns)
			}
		})
	}
}

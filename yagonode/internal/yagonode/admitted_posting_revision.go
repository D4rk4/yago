package yagonode

import (
	"context"
	"fmt"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/rwi"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type admittedPostingRevisionReceiver struct {
	admittedPostingReceiver
	revisions rwi.PostingRevisionReceiver
}

func (r admittedPostingRevisionReceiver) ReceiveRevision(
	ctx context.Context,
	entries []yagomodel.RWIPosting,
	dropStale func(*vault.Txn) error,
) (rwi.Receipt, error) {
	if len(entries) > 0 && storageGrowthRejected(r.admission) {
		return rwi.Receipt{Busy: true, Pause: receiveBusyPauseMilliseconds}, nil
	}
	receipt, err := r.revisions.ReceiveRevision(ctx, entries, dropStale)
	if err != nil {
		return receipt, fmt.Errorf("receive admitted posting revision: %w", err)
	}

	return receipt, nil
}

func postingsWithGrowthAdmission(
	inner rwi.PostingReceiver,
	admission growthAdmission,
) rwi.PostingReceiver {
	admitted := admittedPostingReceiver{inner: inner, admission: admission}
	if revisions, ok := inner.(rwi.PostingRevisionReceiver); ok {
		return admittedPostingRevisionReceiver{
			admittedPostingReceiver: admitted, revisions: revisions,
		}
	}

	return admitted
}

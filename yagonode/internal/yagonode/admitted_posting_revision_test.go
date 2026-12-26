package yagonode

import (
	"context"
	"errors"
	"testing"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/rwi"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type recordingRevisionGrowthReceiver struct {
	recordingPostingGrowthReceiver
	revisions int
}

func (r *recordingRevisionGrowthReceiver) ReceiveRevision(
	_ context.Context,
	_ []yagomodel.RWIPosting,
	dropStale func(*vault.Txn) error,
) (rwi.Receipt, error) {
	r.revisions++

	return rwi.Receipt{}, dropStale(nil)
}

func TestGrowthPressureRefusesAPostingRevision(t *testing.T) {
	pressure := &nodeGrowthAdmission{err: errors.New("pressure")}
	inner := &recordingRevisionGrowthReceiver{}
	storage := storageWithGrowthAdmission(nodeStorage{postingReceiver: inner}, pressure)
	receiver, ok := storage.postingReceiver.(rwi.PostingRevisionReceiver)
	if !ok {
		t.Fatalf("posting receiver type = %T", storage.postingReceiver)
	}
	sweeps := 0
	sweep := func(*vault.Txn) error {
		sweeps++

		return nil
	}
	receipt, err := receiver.ReceiveRevision(t.Context(), []yagomodel.RWIPosting{{}}, sweep)
	if err != nil || !receipt.Busy || receipt.Pause != receiveBusyPauseMilliseconds ||
		inner.revisions != 0 || sweeps != 0 {
		t.Fatalf("pressure: receipt = %+v, %v, sweeps = %d", receipt, err, sweeps)
	}
	if receipt, err := receiver.ReceiveRevision(t.Context(), nil, sweep); err != nil ||
		receipt.Busy || inner.revisions != 1 {
		t.Fatalf("empty revision: receipt = %+v, %v", receipt, err)
	}
	pressure.err = nil
	receipt, err = receiver.ReceiveRevision(t.Context(), []yagomodel.RWIPosting{{}}, sweep)
	if err != nil || receipt.Busy || inner.revisions != 2 || sweeps != 2 {
		t.Fatalf("healthy: receipt = %+v, %v, sweeps = %d", receipt, err, sweeps)
	}
}

func TestAdmittedPostingRevisionReportsTheInnerFailure(t *testing.T) {
	failure := errors.New("sweep failed")
	receiver := postingsWithGrowthAdmission(
		&recordingRevisionGrowthReceiver{}, &nodeGrowthAdmission{},
	).(rwi.PostingRevisionReceiver)
	if _, err := receiver.ReceiveRevision(
		t.Context(), nil, func(*vault.Txn) error { return failure },
	); !errors.Is(err, failure) {
		t.Fatalf("error = %v", err)
	}
}

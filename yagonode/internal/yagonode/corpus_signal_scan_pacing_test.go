package yagonode

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func advanceClockOnCorpusSignalScanRest(t *testing.T, clock *time.Time) *[]time.Duration {
	t.Helper()
	original := waitCorpusSignalScanRest
	t.Cleanup(func() { waitCorpusSignalScanRest = original })
	rests := &[]time.Duration{}
	waitCorpusSignalScanRest = func(ctx context.Context, rest time.Duration) error {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("rest: %w", err)
		}
		*rests = append(*rests, rest)
		*clock = clock.Add(rest)

		return nil
	}

	return rests
}

func TestCorpusSignalScanPacingRestsOnlyAfterFullWorkSlice(t *testing.T) {
	for _, test := range []struct {
		name      string
		batchWork time.Duration
		batches   int
		wantRests []time.Duration
	}{
		{name: "under slice", batchWork: 30 * time.Millisecond, batches: 4, wantRests: nil},
		{
			name: "exact slice", batchWork: 50 * time.Millisecond, batches: 5,
			wantRests: []time.Duration{100 * time.Millisecond, 100 * time.Millisecond},
		},
		{
			name: "long batch", batchWork: 250 * time.Millisecond, batches: 3,
			wantRests: []time.Duration{250 * time.Millisecond, 250 * time.Millisecond},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			clock := time.Unix(1_700_000_000, 0)
			rests := advanceClockOnCorpusSignalScanRest(t, &clock)
			probe := &batchedCorpusProbe{
				batches:   batchedCorpusDocuments(test.batches, 1),
				clock:     &clock,
				batchWork: test.batchWork,
			}
			pacing := newCorpusSignalScanPacing(func() time.Time { return clock })
			if err := scanPacedCorpusSignalBatches(
				t.Context(),
				probe,
				pacing,
				func(documentstore.Document) (bool, error) { return true, nil },
			); err != nil {
				t.Fatalf("paced scan: %v", err)
			}
			if !slices.Equal(*rests, test.wantRests) {
				t.Fatalf("rests = %v, want %v", *rests, test.wantRests)
			}
			var wantRested time.Duration
			for _, rest := range test.wantRests {
				wantRested += rest
			}
			if pacing.rested != wantRested {
				t.Fatalf("rested = %v, want %v", pacing.rested, wantRested)
			}
		})
	}
}

func TestCorpusSignalScanPacingStopsWhenRestIsCanceled(t *testing.T) {
	clock := time.Unix(1_700_000_000, 0)
	rests := advanceClockOnCorpusSignalScanRest(t, &clock)
	ctx, cancel := context.WithCancel(t.Context())
	probe := &batchedCorpusProbe{
		batches:   batchedCorpusDocuments(3, 1),
		clock:     &clock,
		batchWork: corpusSignalScanWorkSlice,
	}
	pacing := newCorpusSignalScanPacing(func() time.Time { return clock })
	err := scanPacedCorpusSignalBatches(
		ctx,
		probe,
		pacing,
		func(documentstore.Document) (bool, error) {
			cancel()

			return true, nil
		},
	)
	if !errors.Is(err, context.Canceled) || len(*rests) != 0 || pacing.rested != 0 ||
		len(probe.continuations) != 1 {
		t.Fatalf("canceled rest = %v, rests %v, rested %v, batches %d",
			err, *rests, pacing.rested, len(probe.continuations))
	}
}

func TestCorpusSignalScanRestWaitsOrRefusesCanceledContext(t *testing.T) {
	if err := waitCorpusSignalScanRest(t.Context(), time.Millisecond); err != nil {
		t.Fatalf("short rest: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := waitCorpusSignalScanRest(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled rest = %v", err)
	}
}

func TestCorpusSignalRefreshLoopRestsInProportionToBusyScanTime(t *testing.T) {
	oldDelay := newCorpusSignalRefreshDelay
	t.Cleanup(func() { newCorpusSignalRefreshDelay = oldDelay })
	ctx, cancel := context.WithCancel(t.Context())
	refreshRests := make(chan time.Duration, 1)
	newCorpusSignalRefreshDelay = func(interval time.Duration) (<-chan time.Time, func()) {
		refreshRests <- interval
		cancel()

		return nil, func() {}
	}
	clock := time.Unix(1_700_000_000, 0)
	scanRests := advanceClockOnCorpusSignalScanRest(t, &clock)
	runCorpusSignalRefreshLoop(ctx, &corpusSignalRefresh{
		documents: &batchedCorpusProbe{
			batches:   batchedCorpusDocuments(3, 1),
			clock:     &clock,
			batchWork: 10 * time.Minute,
		},
		readTime: func() time.Time { return clock },
	})

	if len(*scanRests) != 2 {
		t.Fatalf("scan rests = %v, want two", *scanRests)
	}
	if rest := <-refreshRests; rest != 270*time.Minute {
		t.Fatalf("rest after 30m busy scan in 50m = %v, want 4h30m", rest)
	}
}

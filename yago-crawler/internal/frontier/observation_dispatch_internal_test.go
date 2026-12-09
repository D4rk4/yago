package frontier

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/D4rk4/yago/yago-crawler/internal/crawljob"
	"github.com/D4rk4/yago/yago-crawler/internal/frontiercheckpoint"
)

func TestDispatchedObservationFollowsRetainedTime(t *testing.T) {
	retainedAt := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, tc := range []struct {
		name string
		now  time.Time
		want time.Time
	}{
		{name: "clock advances", now: retainedAt.Add(time.Second), want: retainedAt.Add(time.Second)},
		{name: "clock matches", now: retainedAt, want: retainedAt.Add(2 * time.Nanosecond)},
		{name: "clock goes back", now: retainedAt.Add(-time.Second), want: retainedAt.Add(2 * time.Nanosecond)},
		{name: "clock advances one nanosecond", now: retainedAt.Add(time.Nanosecond), want: retainedAt.Add(2 * time.Nanosecond)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			retained := crawljob.CrawlJob{
				URL: "https://example.org/a", ObservationID: "retained", ObservedAt: retainedAt,
			}
			job := dispatchedObservation(retained, tc.now)
			if job.ObservationID == "" || job.ObservationID == retained.ObservationID {
				t.Fatalf(
					"observation ID = %q, retained = %q",
					job.ObservationID,
					retained.ObservationID,
				)
			}
			if !job.ObservedAt.Equal(tc.want) || job.ObservedAt.Location() != time.UTC {
				t.Fatalf("observation time = %v, want %v UTC", job.ObservedAt, tc.want)
			}
			retained.ObservationID = job.ObservationID
			retained.ObservedAt = job.ObservedAt
			if !reflect.DeepEqual(job, retained) {
				t.Fatalf("dispatch changed work fields: got %+v, want %+v", job, retained)
			}
		})
	}
}

func TestClaimCreatesNewObservationAfterRetainedTime(t *testing.T) {
	crawlFrontier := NewFrontier(1, nil)
	profile := internalProfile(t)
	crawlFrontier.SeedRun(t.Context(), internalRequests(profile, "https://example.org/a"),
		[]byte("claim-observation"), profile, nil)
	retainedAt := time.Now().Add(time.Hour).UTC()
	crawlFrontier.state.ready[0].ObservedAt = retainedAt
	queued := crawlFrontier.state.ready[0]
	job, _, result := crawlFrontier.claimNext(t.Context(), time.Now())
	if result != takeClaimed {
		t.Fatalf("claim result = %v, want claimed", result)
	}
	if job.ObservationID == "" || job.ObservationID == queued.ObservationID ||
		!job.ObservedAt.Equal(
			retainedAt.Add(2*time.Nanosecond),
		) || job.ObservedAt.Location() != time.UTC {
		t.Fatalf("claimed observation = %q at %v, retained = %q at %v",
			job.ObservationID, job.ObservedAt, queued.ObservationID, retainedAt)
	}
	queued.ObservationID = job.ObservationID
	queued.ObservedAt = job.ObservedAt
	if !reflect.DeepEqual(job, queued) {
		t.Fatalf("claim changed work fields: got %+v, want %+v", job, queued)
	}
	crawlFrontier.Done(job, successfulPageOutcome())
}

type recordedObservationPace struct {
	visited crawljob.CrawlJob
}

func (*recordedObservationPace) DueAt(_ crawljob.CrawlJob, now time.Time) time.Time {
	return now
}

func (pace *recordedObservationPace) Visited(job crawljob.CrawlJob, _ time.Time) {
	pace.visited = job
}

func TestClaimPaceRecordsDispatchedObservation(t *testing.T) {
	pace := &recordedObservationPace{}
	crawlFrontier := NewFrontier(1, pace)
	profile := internalProfile(t)
	crawlFrontier.SeedRun(t.Context(), internalRequests(profile, "https://example.org/a"),
		[]byte("paced-observation"), profile, nil)
	job := internalReceive(t, crawlFrontier)
	if !reflect.DeepEqual(pace.visited, job) {
		t.Fatalf("pace recorded %+v, dispatched %+v", pace.visited, job)
	}
	crawlFrontier.Done(job, successfulPageOutcome())
}

type delayedObservationPace struct{}

func (delayedObservationPace) DueAt(_ crawljob.CrawlJob, now time.Time) time.Time {
	return now.Add(time.Hour)
}

func (delayedObservationPace) Visited(crawljob.CrawlJob, time.Time) {}

func TestUnsuccessfulClaimKeepsQueuedObservation(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancelled=%t", cancelled), func(t *testing.T) {
			crawlFrontier := NewFrontier(1, delayedObservationPace{})
			profile := internalProfile(t)
			crawlFrontier.SeedRun(t.Context(), internalRequests(profile, "https://example.org/a"),
				[]byte("waiting-observation"), profile, nil)
			queued := crawlFrontier.state.ready[0]
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if cancelled {
				cancel()
			}
			_, _, result := crawlFrontier.claimNext(ctx, time.Now())
			want := takeWaiting
			if cancelled {
				want = takeStopped
			}
			if result != want {
				t.Fatalf("claim result = %v, want %v", result, want)
			}
			if len(crawlFrontier.state.ready) != 1 ||
				!reflect.DeepEqual(crawlFrontier.state.ready[0], queued) {
				t.Fatalf("queued work changed after refused claim: %+v", crawlFrontier.state.ready)
			}
		})
	}
}

func TestCheckpointHydrationRetainsIdentityUntilEachClaim(t *testing.T) {
	checkpoint := openBoundedRecoveryCheckpoint(t)
	profile := internalProfile(t)
	provenance := []byte("observation-recovery")
	identity := []byte("observation-recovery-order")
	const total = frontiercheckpoint.RecoveryPageBatchSize + 1
	persistBoundedRecoveryPages(t, boundedRecoveryPersistence{
		checkpoint: checkpoint, provenance: provenance, identity: identity,
		profileHandle: profile.Profile.Handle, total: total,
	})
	crawlFrontier := NewFrontier(1, nil, WithCheckpoint(checkpoint))
	finished := make(chan bool, 1)
	seeded := crawlFrontier.SeedRunWithPriority(t.Context(), CrawlRunSeed{
		Provenance: provenance, OrderIdentity: identity,
	}, profile, func(succeeded bool) { finished <- succeeded })
	if seeded.Queued != total {
		t.Fatalf("recovered queued = %d, want %d", seeded.Queued, total)
	}
	queued := crawlFrontier.state.ready[0]
	if queued.ObservationID != "bounded-00-00000" ||
		!queued.ObservedAt.Equal(time.Date(2026, 7, 17, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("initial hydration changed observation: %+v", queued)
	}
	for page := range 129 {
		assertRecoveredObservation(t, crawlFrontier, page)
	}
	if !crawlFrontier.refillBoundedRecovery(t.Context()) {
		t.Fatal("bounded recovery did not refill")
	}
	bucket := crawlFrontier.state.runs[seeded.RunID].pendingByHost["bounded-00.example"]
	last := bucket.queued[len(bucket.queued)-1]
	if last.normURL != boundedRecoveryPageURL(0, total-1) ||
		last.observationID != "bounded-00-00256" ||
		!last.observedAt.Equal(time.Date(2026, 7, 17, 9, 0, total-1, 0, time.UTC)) {
		t.Fatalf("refill hydration changed observation: %+v", last)
	}
	for page := 129; page < total; page++ {
		assertRecoveredObservation(t, crawlFrontier, page)
	}
	select {
	case succeeded := <-finished:
		if !succeeded {
			t.Fatal("recovered run failed")
		}
	case <-time.After(time.Second):
		t.Fatal("recovered run did not settle")
	}
	state, err := checkpoint.Inspect(t.Context(), provenance, identity)
	if err != nil || state.Status != frontiercheckpoint.RunCompleted || state.Pending != 0 {
		t.Fatalf("completed checkpoint = %+v, %v", state, err)
	}
}

func assertRecoveredObservation(t *testing.T, crawlFrontier *Frontier, page int) {
	t.Helper()
	job := internalReceive(t, crawlFrontier)
	previous := crawljob.CrawlJob{
		URL:           boundedRecoveryPageURL(0, page),
		ObservationID: fmt.Sprintf("bounded-00-%05d", page),
		ObservedAt:    time.Date(2026, 7, 17, 9, 0, page, 0, time.UTC),
	}
	assertNewObservation(t, job, previous)
	crawlFrontier.Done(job, successfulPageOutcome())
}

func assertNewObservation(t *testing.T, job, previous crawljob.CrawlJob) {
	t.Helper()
	if job.URL != previous.URL || job.ObservationID == "" ||
		job.ObservationID == previous.ObservationID || !job.ObservedAt.After(previous.ObservedAt) {
		t.Fatalf("new observation = %+v, previous = %+v", job, previous)
	}
}

func TestAbandonClearsActiveProgressBeforeNewObservationCompletes(t *testing.T) {
	checkpoint := openBoundedRecoveryCheckpoint(t)
	profile := internalProfile(t)
	provenance := []byte("observation-progress")
	identity := []byte("observation-progress-order")
	crawlFrontier := NewFrontier(1, nil, WithCheckpoint(checkpoint), WithMaxHostConcurrency(1))
	finished := make(chan bool, 1)
	seeded := crawlFrontier.SeedRunWithPriority(t.Context(), CrawlRunSeed{
		Requests:   internalRequests(profile, "https://example.org/a"),
		Provenance: provenance, OrderIdentity: identity,
	}, profile, func(succeeded bool) { finished <- succeeded })
	first := internalReceive(t, crawlFrontier)
	crawlFrontier.RecordHostFetchOutcome(t.Context(), first, true)
	run := crawlFrontier.state.runs[seeded.RunID]
	if _, ok := run.pageHostProgress[first.ObservationID]; !ok {
		t.Fatal("first observation did not stage host progress")
	}
	crawlFrontier.Abandon(first)
	if len(run.pageHostProgress) != 0 || crawlFrontier.RunPending(seeded.RunID) != 1 {
		t.Fatalf("abandoned progress = %+v, pending = %d", run.pageHostProgress,
			crawlFrontier.RunPending(seeded.RunID))
	}
	second := internalReceive(t, crawlFrontier)
	assertNewObservation(t, second, first)
	crawlFrontier.RecordHostFetchOutcome(t.Context(), second, true)
	if _, ok := run.pageHostProgress[second.ObservationID]; !ok {
		t.Fatal("second observation did not stage host progress")
	}
	crawlFrontier.Done(second, successfulPageOutcome())
	select {
	case succeeded := <-finished:
		if !succeeded {
			t.Fatal("returned run failed")
		}
	case <-time.After(time.Second):
		t.Fatal("returned run did not settle")
	}
	snapshot, err := checkpoint.Load(t.Context(), provenance)
	if err != nil || snapshot.Counters.Pending != 0 || len(snapshot.Outstanding) != 0 ||
		snapshot.HostStates["example.org"].Failures != 2 {
		t.Fatalf("completed checkpoint = %+v, %v", snapshot, err)
	}
	if len(run.pageHostProgress) != 0 {
		t.Fatalf("completed progress remains staged: %+v", run.pageHostProgress)
	}
}

func TestRebindingReturnsStaleWorkWithNewObservation(t *testing.T) {
	profile := internalProfile(t)
	provenance := []byte("observation-rebind")
	crawlFrontier := NewFrontier(1, nil, WithMaxHostConcurrency(1))
	finished := make(chan bool, 1)
	seeded := crawlFrontier.SeedRunWithPriority(t.Context(), CrawlRunSeed{
		Requests:   internalRequests(profile, "https://example.org/a"),
		Provenance: provenance, LeaseID: "old-lease",
	}, profile, func(succeeded bool) { finished <- succeeded })
	first := internalReceive(t, crawlFrontier)
	if result := crawlFrontier.RebindRunLease(
		provenance,
		"wrong-lease",
		"new-lease",
	); result != RunLeaseBindingConflict {
		t.Fatalf("wrong lease rebind = %v", result)
	}
	if result := crawlFrontier.RebindRunLease(
		provenance,
		"old-lease",
		"new-lease",
	); result != RunLeaseRebound {
		t.Fatalf("rebind = %v", result)
	}
	crawlFrontier.Done(first, successfulPageOutcome())
	if pending := crawlFrontier.RunPending(seeded.RunID); pending != 1 {
		t.Fatalf("pending after stale completion = %d, want 1", pending)
	}
	second := internalReceive(t, crawlFrontier)
	assertNewObservation(t, second, first)
	if second.LeaseID != "new-lease" {
		t.Fatalf("replacement lease = %q", second.LeaseID)
	}
	crawlFrontier.Done(second, successfulPageOutcome())
	select {
	case succeeded := <-finished:
		if !succeeded {
			t.Fatal("rebound run failed")
		}
	case <-time.After(time.Second):
		t.Fatal("rebound run did not settle")
	}
}

package recrawlfrontier

import (
	"bytes"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/observationorder"
)

func scheduledProfilePage(t *testing.T) (*Frontier, *ctrlEngine) {
	t.Helper()
	frontier, engine := openCtrlFrontier(t)
	profile := profileWithRecrawl("Rejected", time.Hour)
	if err := frontier.RecordProfile(
		t.Context(), profile, yagocrawlcontract.CrawlOrderPriorityNormal,
	); err != nil {
		t.Fatal(err)
	}
	mustObserve(t, frontier, observation{
		url: validatedPageURL, handle: profile.Handle, interval: time.Hour, at: testBase,
	})

	return frontier, engine
}

func recordRejected(t *testing.T, frontier *Frontier, at time.Time) {
	t.Helper()
	if err := frontier.RecordRejectedFetch(
		t.Context(), validatedPageURL, at, observationorder.Observation{ObservedAt: at},
	); err != nil {
		t.Fatalf("record rejected fetch: %v", err)
	}
}

func TestRejectedFetchStretchesTheIntervalUpToTheLimit(t *testing.T) {
	frontier, engine := scheduledProfilePage(t)
	handle := readAdaptiveRecord(t, engine, validatedPageURL).ProfileHandle
	at := testBase
	for _, minutes := range []time.Duration{90, 135, 202, 303, 455, 480, 480} {
		at = at.Add(10 * time.Hour)
		recordRejected(t, frontier, at)
		record := readAdaptiveRecord(t, engine, validatedPageURL)
		if record.Interval.Truncate(time.Minute) != minutes*time.Minute ||
			!record.NextDueAt.Equal(at.Add(record.Interval)) || record.ProfileHandle != handle {
			t.Fatalf("schedule = %+v, want %d minutes", record, minutes)
		}
		if len(engine.buckets[dueBucket]) != 1 {
			t.Fatalf("due entries = %d", len(engine.buckets[dueBucket]))
		}
	}
}

func TestRejectedFetchWithoutAScheduleGetsNone(t *testing.T) {
	frontier, engine := openCtrlFrontier(t)
	recordRejected(t, frontier, testBase)
	if len(engine.buckets[recordBucket]) != 0 || len(engine.buckets[dueBucket]) != 0 {
		t.Fatalf("rejected fetch created a schedule: %v", engine.buckets[recordBucket])
	}
}

func TestRejectedFetchKeepsTheScheduleItCannotImprove(t *testing.T) {
	for name, prepare := range map[string]func(*testing.T) (*Frontier, *ctrlEngine, time.Time){
		"replayed observation": func(t *testing.T) (*Frontier, *ctrlEngine, time.Time) {
			frontier, engine := scheduledProfilePage(t)

			return frontier, engine, testBase
		},
		"unknown profile": func(t *testing.T) (*Frontier, *ctrlEngine, time.Time) {
			frontier, engine := boundFrontier(t)

			return frontier, engine, testBase.Add(time.Hour)
		},
	} {
		t.Run(name, func(t *testing.T) {
			frontier, engine, at := prepare(t)
			before := storedScheduleBytes(t, engine)
			recordRejected(t, frontier, at)
			if after := storedScheduleBytes(t, engine); !bytes.Equal(before, after) {
				t.Fatalf("schedule = %s, want %s", after, before)
			}
		})
	}
}

func TestRejectedFetchReportsStorageErrors(t *testing.T) {
	for name, corrupt := range map[string]func(*ctrlEngine, string){
		"schedule": func(e *ctrlEngine, _ string) {
			e.seed(recordBucket, hashKey(t, validatedPageURL), []byte("{corrupt"))
		},
		"profile": func(e *ctrlEngine, handle string) {
			e.seed(profileBucket, handle, []byte("{corrupt"))
		},
		"write": func(e *ctrlEngine, _ string) { e.failPut[recordBucket] = true },
	} {
		t.Run(name, func(t *testing.T) {
			frontier, engine := scheduledProfilePage(t)
			corrupt(engine, readAdaptiveRecord(t, engine, validatedPageURL).ProfileHandle)
			at := testBase.Add(time.Hour)
			if err := frontier.RecordRejectedFetch(
				t.Context(), validatedPageURL, at, observationorder.Observation{ObservedAt: at},
			); err == nil {
				t.Fatal("storage error was hidden")
			}
		})
	}
}

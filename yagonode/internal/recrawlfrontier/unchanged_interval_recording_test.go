package recrawlfrontier

import (
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
)

func TestNotModifiedUsesProfileIntervalBounds(t *testing.T) {
	for _, test := range []struct {
		name     string
		interval time.Duration
		want     time.Duration
	}{
		{name: "stretch", interval: time.Hour, want: 90 * time.Minute},
		{name: "raise floor", interval: 2 * time.Hour, want: 2 * time.Hour},
		{name: "lower ceiling", interval: 5 * time.Minute, want: 40 * time.Minute},
	} {
		t.Run(test.name, func(t *testing.T) {
			frontier, engine := boundFrontier(t)
			page := unchangedPage(testBase.Add(time.Hour))
			page.ProfileInterval = &test.interval
			if !mustRecordUnchanged(t, frontier, page) {
				t.Fatal("matching not-modified observation was refused")
			}
			record := readAdaptiveRecord(t, engine, validatedPageURL)
			if record.Interval != test.want ||
				!record.NextDueAt.Equal(page.ObservedAt.Add(test.want)) {
				t.Fatalf("not-modified schedule = %+v, want interval %v", record, test.want)
			}
		})
	}
}

func TestNotModifiedWithoutProfileKeepsCurrentInterval(t *testing.T) {
	frontier, engine := boundFrontier(t)
	page := unchangedPage(testBase.Add(time.Hour))
	if !mustRecordUnchanged(t, frontier, page) {
		t.Fatal("matching not-modified observation was refused")
	}
	if record := readAdaptiveRecord(t, engine, validatedPageURL); record.Interval != time.Hour {
		t.Fatalf("interval without profile = %v, want 1h", record.Interval)
	}
}

func TestNotModifiedUsesStoredProfileWhenLeaseIsUnavailable(t *testing.T) {
	frontier, engine := boundFrontier(t)
	profile := yagocrawlcontract.CrawlProfile{Handle: "handle-a", RecrawlIfOlder: 2 * time.Hour}
	if err := frontier.RecordProfile(
		t.Context(),
		profile,
		yagocrawlcontract.CrawlOrderPriorityNormal,
	); err != nil {
		t.Fatal(err)
	}
	page := unchangedPage(testBase.Add(time.Hour))
	if !mustRecordUnchanged(t, frontier, page) {
		t.Fatal("matching not-modified observation was refused")
	}
	record := readAdaptiveRecord(t, engine, validatedPageURL)
	if record.Interval != 2*time.Hour || !record.NextDueAt.Equal(page.ObservedAt.Add(2*time.Hour)) {
		t.Fatalf("schedule without live lease = %+v", record)
	}
}

func TestNotModifiedFailsWhenStoredProfileIsUnreadable(t *testing.T) {
	frontier, engine := boundFrontier(t)
	engine.seed(profileBucket, "handle-a", []byte("{"))
	recorded, err := frontier.RecordUnchangedPage(
		t.Context(),
		unchangedPage(testBase.Add(time.Hour)),
	)
	if err == nil || recorded {
		t.Fatalf("unreadable profile recorded = %v, error = %v", recorded, err)
	}
	record := readAdaptiveRecord(t, engine, validatedPageURL)
	if record.Interval != time.Hour {
		t.Fatalf("unreadable profile changed interval = %v", record.Interval)
	}
}

func TestNotModifiedWithDisabledProfileRemovesSchedule(t *testing.T) {
	frontier, engine := boundFrontier(t)
	page := unchangedPage(testBase.Add(-time.Hour))
	interval := time.Duration(0)
	page.ProfileInterval = &interval
	if !mustRecordUnchanged(t, frontier, page) {
		t.Fatal("matching not-modified observation was refused")
	}
	if len(engine.buckets[recordBucket]) != 0 || len(engine.buckets[dueBucket]) != 0 {
		t.Fatalf("disabled schedule remains: %+v", engine.buckets)
	}
}

func TestDisabledProfileRetainsScheduleWhenRemovalFails(t *testing.T) {
	frontier, engine := boundFrontier(t)
	engine.failDel[dueBucket] = true
	page := unchangedPage(testBase.Add(time.Hour))
	interval := time.Duration(0)
	page.ProfileInterval = &interval
	recorded, err := frontier.RecordUnchangedPage(t.Context(), page)
	if err == nil || recorded {
		t.Fatalf("failed removal recorded = %v, error = %v", recorded, err)
	}
	record := readAdaptiveRecord(t, engine, validatedPageURL)
	if record.Interval != time.Hour {
		t.Fatalf("failed removal changed interval = %v", record.Interval)
	}
}

func TestStaleNotModifiedDoesNotStretchInterval(t *testing.T) {
	frontier, engine := boundFrontier(t)
	page := unchangedPage(testBase.Add(-time.Second))
	interval := time.Hour
	page.ProfileInterval = &interval
	if mustRecordUnchanged(t, frontier, page) {
		t.Fatal("stale not-modified observation was accepted")
	}
	record := readAdaptiveRecord(t, engine, validatedPageURL)
	if record.Interval != time.Hour || !record.NextDueAt.Equal(testBase.Add(time.Hour)) {
		t.Fatalf("stale not-modified schedule = %+v", record)
	}
}

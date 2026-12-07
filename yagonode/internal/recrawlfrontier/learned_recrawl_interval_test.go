package recrawlfrontier

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/observationorder"
)

func TestLearnedRecrawlInterval(t *testing.T) {
	day := 24 * time.Hour
	for _, test := range []struct {
		name      string
		stored    time.Duration
		profile   time.Duration
		found     bool
		unchanged bool
		want      time.Duration
	}{
		{name: "first changed fetch", profile: time.Hour, want: time.Hour},
		{name: "first unchanged fetch", profile: time.Hour, unchanged: true, want: time.Hour},
		{name: "unchanged fetch", stored: 2 * time.Hour, profile: time.Hour, found: true, unchanged: true, want: 3 * time.Hour},
		{name: "fractional nanosecond", stored: 3, profile: 1, found: true, unchanged: true, want: 4},
		{name: "changed resets", stored: 4 * time.Hour, profile: time.Hour, found: true, want: time.Hour},
		{name: "zero stored interval", profile: time.Hour, found: true, unchanged: true, want: time.Hour},
		{name: "negative stored interval", stored: -time.Hour, profile: time.Hour, found: true, unchanged: true, want: time.Hour},
		{name: "profile floor", stored: time.Hour, profile: 2 * time.Hour, found: true, unchanged: true, want: 2 * time.Hour},
		{name: "profile ceiling", stored: 7 * time.Hour, profile: time.Hour, found: true, unchanged: true, want: 8 * time.Hour},
		{name: "absolute ceiling", stored: 300 * day, profile: 60 * day, found: true, unchanged: true, want: 365 * day},
		{name: "extreme stored interval", stored: 1<<63 - 1, profile: time.Hour, found: true, unchanged: true, want: 8 * time.Hour},
		{name: "maximum profile interval", stored: 365 * day, profile: 365 * day, found: true, unchanged: true, want: 365 * day},
		{name: "profile above a year", stored: 400 * day, profile: 400 * day, found: true, unchanged: true, want: 400 * day},
		{name: "large profile floor", stored: 300 * day, profile: 400 * day, found: true, unchanged: true, want: 400 * day},
		{name: "large profile ceiling", stored: 500 * day, profile: 400 * day, found: true, unchanged: true, want: 400 * day},
		{name: "extreme profile interval", stored: 1<<63 - 1, profile: 1<<63 - 1, found: true, unchanged: true, want: 1<<63 - 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := learnedRecrawlInterval(test.stored, test.profile, test.found, test.unchanged)
			if got != test.want {
				t.Fatalf("learned interval = %v, want %v", got, test.want)
			}
		})
	}
}

func readAdaptiveRecord(t *testing.T, engine *ctrlEngine, url string) scheduleRecord {
	t.Helper()
	var record scheduleRecord
	if err := json.Unmarshal(engine.buckets[recordBucket][hashKey(t, url)], &record); err != nil {
		t.Fatalf("read schedule: %v", err)
	}
	return record
}

func TestUnchangedFetchLearnsThenChangedFetchResets(t *testing.T) {
	frontier, engine := openCtrlFrontier(t)
	profile := profileWithRecrawl("Adaptive", time.Hour)
	url := "https://example.test/learned"
	if err := frontier.RecordProfileFetch(
		t.Context(),
		url,
		profile,
		testBase,
		time.Time{},
	); err != nil {
		t.Fatal(err)
	}
	if record := readAdaptiveRecord(t, engine, url); record.Interval != time.Hour {
		t.Fatalf("first interval = %v, want 1h", record.Interval)
	}
	fetched := testBase.Add(time.Hour)
	if err := frontier.RecordUnchangedProfileFetches(
		t.Context(), []string{url}, []yagocrawlcontract.CrawlProfile{profile},
		[]time.Time{fetched}, []time.Time{{}},
	); err != nil {
		t.Fatal(err)
	}
	if record := readAdaptiveRecord(t, engine, url); record.Interval != 90*time.Minute ||
		!record.NextDueAt.Equal(fetched.Add(90*time.Minute)) {
		t.Fatalf("unchanged schedule = %+v", record)
	}
	if err := frontier.RecordProfileFetch(
		t.Context(),
		url,
		profile,
		fetched.Add(time.Hour),
		time.Time{},
	); err != nil {
		t.Fatal(err)
	}
	if record := readAdaptiveRecord(t, engine, url); record.Interval != time.Hour {
		t.Fatalf("changed interval = %v, want 1h", record.Interval)
	}
}

func TestLargeProfileKeepsItsIntervalAfterAnUnchangedFetch(t *testing.T) {
	frontier, engine := openCtrlFrontier(t)
	base := 400 * 24 * time.Hour
	profile := profileWithRecrawl("Large", base)
	if err := profile.Validate(); err != nil {
		t.Fatal(err)
	}
	url := "https://example.test/large"
	if err := frontier.RecordProfileFetch(
		t.Context(),
		url,
		profile,
		testBase,
		time.Time{},
	); err != nil {
		t.Fatal(err)
	}
	at := testBase.Add(base)
	if err := frontier.RecordUnchangedProfileFetches(
		t.Context(), []string{url}, []yagocrawlcontract.CrawlProfile{profile},
		[]time.Time{at}, []time.Time{{}},
	); err != nil {
		t.Fatal(err)
	}
	if record := readAdaptiveRecord(t, engine, url); record.Interval != base ||
		!record.NextDueAt.Equal(at.Add(base)) {
		t.Fatalf(
			"unchanged schedule = %+v, want interval %v and due %v",
			record,
			base,
			at.Add(base),
		)
	}
}

func TestUnchangedFetchWithoutOutcomeKeepsProfileInterval(t *testing.T) {
	frontier, engine := openCtrlFrontier(t)
	profile := profileWithRecrawl("Fallback", time.Hour)
	url := "https://example.test/fallback"
	if err := frontier.RecordProfileFetch(
		t.Context(),
		url,
		profile,
		testBase,
		time.Time{},
	); err != nil {
		t.Fatal(err)
	}
	if err := frontier.RecordUnchangedFetches(t.Context(), []string{url}, []string{profile.Handle},
		[]time.Time{testBase.Add(time.Hour)}, nil); err != nil {
		t.Fatal(err)
	}
	if record := readAdaptiveRecord(t, engine, url); record.Interval != 90*time.Minute {
		t.Fatalf("unchanged interval = %v, want 90m", record.Interval)
	}
	if err := frontier.RecordFetches(t.Context(), []string{url}, []string{profile.Handle},
		[]time.Time{testBase.Add(2 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if record := readAdaptiveRecord(t, engine, url); record.Interval != time.Hour {
		t.Fatalf("fallback interval = %v, want 1h", record.Interval)
	}
}

func TestObservedFetchOrderingAndReplay(t *testing.T) {
	frontier, engine := openCtrlFrontier(t)
	profile := profileWithRecrawl("Ordering", time.Hour)
	url := "https://example.test/ordered"
	at := testBase.Add(time.Hour)
	record := func(identity observationorder.Observation, unchanged bool) {
		t.Helper()
		if err := frontier.RecordObservedFetches(t.Context(), ObservedFetches{
			URLs: []string{url}, Profiles: []yagocrawlcontract.CrawlProfile{profile},
			FetchedAt: []time.Time{at.Add(time.Minute)}, SourceModifiedAt: []time.Time{{}},
			Observations: []observationorder.Observation{identity}, Unchanged: unchanged,
		}); err != nil {
			t.Fatal(err)
		}
	}
	middle := observationorder.Observation{ObservedAt: at, ObservationID: "middle"}
	record(middle, false)
	record(middle, true)
	record(observationorder.Observation{ObservedAt: at, ObservationID: "a"}, true)
	if got := readAdaptiveRecord(
		t,
		engine,
		url,
	); got.Interval != time.Hour ||
		got.ObservationID != "middle" {
		t.Fatalf("replay or older fetch changed schedule: %+v", got)
	}
	record(observationorder.Observation{ObservedAt: at, ObservationID: "z"}, true)
	got := readAdaptiveRecord(t, engine, url)
	if got.Interval != 90*time.Minute || got.ObservationID != "z" ||
		!got.NextDueAt.Equal(at.Add(time.Minute+90*time.Minute)) {
		t.Fatalf("newer fetch schedule = %+v", got)
	}
}

func TestObservedFetchBatchRejectsMismatchedIdentities(t *testing.T) {
	frontier, _ := openCtrlFrontier(t)
	profile := profileWithRecrawl("Batch", time.Hour)
	url := []string{"https://example.test/batch"}
	fetched := []time.Time{testBase}
	if err := frontier.RecordObservedFetches(t.Context(), ObservedFetches{
		URLs: url, Profiles: []yagocrawlcontract.CrawlProfile{profile}, FetchedAt: fetched,
		SourceModifiedAt: []time.Time{{}}, Observations: []observationorder.Observation{},
	}); err == nil {
		t.Fatal("mismatched profile identities accepted")
	}
	if err := frontier.RecordObservedFetches(t.Context(), ObservedFetches{
		URLs: url, ProfileHandles: []string{profile.Handle}, FetchedAt: fetched,
		Observations: []observationorder.Observation{},
	}); err == nil {
		t.Fatal("mismatched registered identities accepted")
	}
	if err := frontier.RecordProfile(
		t.Context(),
		profile,
		yagocrawlcontract.CrawlOrderPriorityNormal,
	); err != nil {
		t.Fatal(err)
	}
	if err := frontier.RecordObservedFetches(t.Context(), ObservedFetches{
		URLs:           url,
		ProfileHandles: []string{profile.Handle},
		FetchedAt:      fetched,
		Observations: []observationorder.Observation{
			{ObservedAt: testBase, ObservationID: "valid"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if due := claim(t, frontier, testBase.Add(time.Hour), 1); len(due) != 1 {
		t.Fatalf("valid registered fetch due = %+v", due)
	}
}

func TestClaimDueAdvancesByLearnedInterval(t *testing.T) {
	frontier := openTestFrontier(t)
	profile := profileWithRecrawl("Claim learned", time.Hour)
	url := "https://example.test/claim"
	if err := frontier.RecordProfileFetch(
		t.Context(),
		url,
		profile,
		testBase,
		time.Time{},
	); err != nil {
		t.Fatal(err)
	}
	observed := testBase.Add(time.Hour)
	if err := frontier.RecordUnchangedProfileFetches(
		t.Context(),
		[]string{url},
		[]yagocrawlcontract.CrawlProfile{
			profile,
		},
		[]time.Time{observed},
		[]time.Time{{}},
	); err != nil {
		t.Fatal(err)
	}
	dueAt := observed.Add(90 * time.Minute)
	if due := claim(t, frontier, dueAt, 1); len(due) != 1 {
		t.Fatalf("first claim = %+v", due)
	}
	if due := claim(t, frontier, dueAt.Add(time.Hour), 1); len(due) != 0 {
		t.Fatalf("claimed at base interval = %+v", due)
	}
	if due := claim(t, frontier, dueAt.Add(90*time.Minute), 1); len(due) != 1 {
		t.Fatalf("claim at learned interval = %+v", due)
	}
}

func TestUnchangedFetchAppliesSourceModificationToLearnedInterval(t *testing.T) {
	frontier := openTestFrontier(t)
	profile := profileWithRecrawl("Hint", time.Hour)
	url := "https://example.test/hint"
	if err := frontier.RecordProfileFetch(
		t.Context(),
		url,
		profile,
		testBase,
		time.Time{},
	); err != nil {
		t.Fatal(err)
	}
	observed := testBase.Add(time.Hour)
	if err := frontier.RecordUnchangedProfileFetches(t.Context(), []string{url},
		[]yagocrawlcontract.CrawlProfile{profile}, []time.Time{observed},
		[]time.Time{observed.Add(-30 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if due := claim(t, frontier, observed.Add(time.Hour-time.Second), 1); len(due) != 0 {
		t.Fatalf("claimed before hint = %+v", due)
	}
	if due := claim(t, frontier, observed.Add(time.Hour), 1); len(due) != 1 {
		t.Fatalf("hinted claim = %+v", due)
	}
}

func TestUnchangedFetchWithDisabledProfileRemovesSchedule(t *testing.T) {
	frontier, engine := openCtrlFrontier(t)
	profile := profileWithRecrawl("Disabled", time.Hour)
	url := "https://example.test/disabled"
	if err := frontier.RecordProfileFetch(
		t.Context(),
		url,
		profile,
		testBase,
		time.Time{},
	); err != nil {
		t.Fatal(err)
	}
	profile.RecrawlIfOlder = 0
	if err := frontier.RecordUnchangedProfileFetches(
		t.Context(),
		[]string{url},
		[]yagocrawlcontract.CrawlProfile{
			profile,
		},
		[]time.Time{testBase.Add(-time.Hour)},
		[]time.Time{{}},
	); err != nil {
		t.Fatal(err)
	}
	if len(engine.buckets[recordBucket]) != 0 || len(engine.buckets[dueBucket]) != 0 {
		t.Fatalf("disabled schedule remains: %+v", engine.buckets)
	}
}

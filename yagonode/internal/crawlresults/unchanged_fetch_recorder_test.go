package crawlresults

import (
	"context"
	"errors"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
)

type unchangedFetchProbe struct {
	urls     []string
	handles  []string
	fetched  []time.Time
	modified []time.Time
	calls    int
	err      error
}

func (*unchangedFetchProbe) RecordFetch(context.Context, string, string, time.Time) error {
	return nil
}

func (p *unchangedFetchProbe) RecordUnchangedFetches(
	_ context.Context,
	urls, handles []string,
	fetched, modified []time.Time,
) error {
	p.calls++
	p.urls, p.handles, p.fetched, p.modified = urls, handles, fetched, modified
	return p.err
}

type unchangedProfileProbe struct {
	unchangedFetchProbe
	profiles []yagocrawlcontract.CrawlProfile
}

func (p *unchangedProfileProbe) RecordUnchangedProfileFetches(
	_ context.Context,
	urls []string,
	profiles []yagocrawlcontract.CrawlProfile,
	fetched, modified []time.Time,
) error {
	p.calls++
	p.urls, p.profiles, p.fetched, p.modified = urls, profiles, fetched, modified
	return p.err
}

type unchangedFallbackProbe struct {
	urls []string
}

func (*unchangedFallbackProbe) RecordFetch(context.Context, string, string, time.Time) error {
	return nil
}

func (p *unchangedFallbackProbe) RecordFetches(
	_ context.Context,
	urls, _ []string,
	_ []time.Time,
) error {
	p.urls = urls
	return nil
}

func unchangedDelivery(url, handle string, fetched time.Time) IngestDelivery {
	return IngestDelivery{Batch: yagocrawlcontract.IngestBatch{
		SourceURL: url, ProfileHandle: handle, SourceModifiedAt: fetched.Add(-time.Hour),
		Document: yagocrawlcontract.DocumentIngest{NormalizedURL: url, FetchedAt: fetched},
	}}
}

func TestUnchangedFetchRecorderSelectsLiveProfiles(t *testing.T) {
	fetched := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	first := unchangedDelivery("https://example.test/first", "profile", fetched)
	second := unchangedDelivery("https://example.test/second", "profile", fetched.Add(time.Hour))
	first.CrawlProfile = &yagocrawlcontract.CrawlProfile{
		Handle:         "profile",
		RecrawlIfOlder: time.Hour,
	}
	second.CrawlProfile = &yagocrawlcontract.CrawlProfile{
		Handle:         "profile",
		RecrawlIfOlder: 2 * time.Hour,
	}
	probe := &unchangedProfileProbe{}
	consumer := &IngestConsumer{recorder: probe}
	consumer.recordUnchangedFetchGroup(t.Context(), []IngestDelivery{first, second})
	if !reflect.DeepEqual(
		probe.urls,
		[]string{first.Batch.SourceURL, second.Batch.SourceURL},
	) ||
		len(probe.profiles) != 2 ||
		probe.profiles[0].RecrawlIfOlder != time.Hour ||
		probe.profiles[1].RecrawlIfOlder != 2*time.Hour ||
		!reflect.DeepEqual(
			probe.fetched,
			[]time.Time{first.Batch.Document.FetchedAt, second.Batch.Document.FetchedAt},
		) ||
		!reflect.DeepEqual(
			probe.modified,
			[]time.Time{first.Batch.SourceModifiedAt, second.Batch.SourceModifiedAt},
		) ||
		len(probe.handles) != 0 {
		t.Fatalf("profile recorder = %+v", probe)
	}
}

func TestUnchangedFetchRecorderFallsBackToKnownProfiles(t *testing.T) {
	fetched := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	first := unchangedDelivery("https://example.test/first", "profile", fetched)
	second := unchangedDelivery("https://example.test/second", "other", fetched.Add(time.Hour))
	first.CrawlProfile = &yagocrawlcontract.CrawlProfile{
		Handle:         "profile",
		RecrawlIfOlder: time.Hour,
	}
	second.CrawlProfile = &yagocrawlcontract.CrawlProfile{
		Handle:         "wrong",
		RecrawlIfOlder: 2 * time.Hour,
	}
	probe := &unchangedProfileProbe{}
	consumer := &IngestConsumer{recorder: probe}
	consumer.recordUnchangedFetchGroup(t.Context(), []IngestDelivery{first, second})
	if !reflect.DeepEqual(probe.urls, []string{first.Batch.SourceURL, second.Batch.SourceURL}) ||
		!reflect.DeepEqual(
			probe.handles,
			[]string{"profile", "other"},
		) || len(probe.profiles) != 0 {
		t.Fatalf("known profile recorder = %+v", probe)
	}
}

func TestUnchangedFetchRecorderFallsBackWithoutCapability(t *testing.T) {
	fetched := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	page := unchangedDelivery("https://example.test/page", "profile", fetched)
	probe := &unchangedFallbackProbe{}
	consumer := &IngestConsumer{recorder: probe}
	consumer.recordUnchangedFetchGroup(t.Context(), []IngestDelivery{page})
	if !reflect.DeepEqual(probe.urls, []string{page.Batch.SourceURL}) {
		t.Fatalf("fallback recorder URLs = %v", probe.urls)
	}
}

func TestUnchangedFetchRecorderSkipsIncompletePages(t *testing.T) {
	fetched := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	valid := unchangedDelivery("https://example.test/page", "profile", fetched)
	missingURL := valid
	missingURL.Batch.SourceURL = ""
	missingDocument := valid
	missingDocument.Batch.Document = yagocrawlcontract.DocumentIngest{}
	missingTime := valid
	missingTime.Batch.Document.FetchedAt = time.Time{}
	probe := &unchangedFetchProbe{}
	consumer := &IngestConsumer{recorder: probe}
	consumer.recordUnchangedFetchGroup(
		t.Context(),
		[]IngestDelivery{missingURL, missingDocument, missingTime},
	)
	if len(probe.urls) != 0 {
		t.Fatalf("invalid pages recorded: %v", probe.urls)
	}
	consumer.recordUnchangedFetchGroup(
		t.Context(),
		[]IngestDelivery{missingURL, valid, missingTime},
	)
	if !reflect.DeepEqual(probe.urls, []string{valid.Batch.SourceURL}) {
		t.Fatalf("valid pages recorded: %v", probe.urls)
	}
}

func TestUnchangedFetchRecorderFailureDoesNotStopIngest(t *testing.T) {
	probe := &unchangedFetchProbe{err: errors.New("schedule unavailable")}
	consumer := &IngestConsumer{recorder: probe}
	page := unchangedDelivery("https://example.test/page", "profile", time.Now())
	consumer.recordUnchangedFetchGroup(t.Context(), []IngestDelivery{page})
	if len(probe.urls) != 1 {
		t.Fatalf("recorder calls = %v", probe.urls)
	}
}

type observedFetchProbe struct {
	unchangedFetchProbe
	fetches   []ObservedFetch
	unchanged bool
}

func (p *observedFetchProbe) RecordObservedFetches(
	_ context.Context, fetches []ObservedFetch, unchanged bool,
) error {
	p.calls++
	p.fetches = fetches
	p.unchanged = unchanged
	return p.err
}

type scheduleFailureObserver struct {
	noopIngestObserver
	failures int
}

func (o *scheduleFailureObserver) ObserveScheduleFailure() { o.failures++ }

func TestObservedFetchRecorderCarriesIdentityAndLeaseProfile(t *testing.T) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	profile := yagocrawlcontract.CrawlProfile{Handle: "profile", RecrawlIfOlder: time.Hour}
	page := unchangedDelivery("https://example.test/target", profile.Handle, base.Add(time.Hour))
	page.Batch.RedirectSourceURL = "https://example.test/requested"
	page.Batch.ObservedAt = base
	page.Batch.ObservationID = "observation"
	page.CrawlProfile = &profile
	probe := &observedFetchProbe{}
	consumer := &IngestConsumer{recorder: probe}
	consumer.recordUnchangedFetchGroup(t.Context(), []IngestDelivery{{}, page})
	if probe.calls != 1 || probe.unchanged || len(probe.fetches) != 1 {
		t.Fatalf("redirect fetches = %+v, unchanged = %v", probe.fetches, probe.unchanged)
	}
	fetch := probe.fetches[0]
	if fetch.URL != page.Batch.RedirectSourceURL || fetch.Profile == nil ||
		*fetch.Profile != profile || fetch.ProfileHandle != profile.Handle ||
		!fetch.FetchedAt.Equal(page.Batch.Document.FetchedAt) ||
		!fetch.SourceModifiedAt.Equal(page.Batch.SourceModifiedAt) ||
		!fetch.Observation.ObservedAt.Equal(base) ||
		fetch.Observation.ObservationID != "observation" {
		t.Fatalf("observed fetch = %+v", fetch)
	}
	page.Batch.RedirectSourceURL = ""
	page.CrawlProfile = &yagocrawlcontract.CrawlProfile{Handle: "other"}
	consumer.recordUnchangedFetchGroup(t.Context(), []IngestDelivery{page})
	if probe.calls != 2 || !probe.unchanged || probe.fetches[0].Profile != nil {
		t.Fatalf("unchanged fetches = %+v, unchanged = %v", probe.fetches, probe.unchanged)
	}
	consumer.recordFetchGroup(t.Context(), []IngestDelivery{{}, page})
	if probe.calls != 3 || probe.unchanged || len(probe.fetches) != 1 {
		t.Fatalf("changed fetches = %+v, unchanged = %v", probe.fetches, probe.unchanged)
	}
	consumer.recordFetchGroup(t.Context(), []IngestDelivery{{}})
	if probe.calls != 3 {
		t.Fatalf("incomplete fetch reached recorder: %d calls", probe.calls)
	}
}

func TestObservedFetchRecorderReportsScheduleFailures(t *testing.T) {
	page := unchangedDelivery(
		"https://example.test/page",
		"profile",
		time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
	)
	probe := &observedFetchProbe{}
	observer := &scheduleFailureObserver{}
	validators := &validatorOrderRecorder{}
	consumer := &IngestConsumer{recorder: probe, observer: observer, conditional: validators}
	probe.err = errors.New("schedule unavailable")
	consumer.recordFetch(t.Context(), page)
	if observer.failures != 1 || probe.calls != 1 || len(validators.clears) != 1 {
		t.Fatalf(
			"schedule failures = %d, calls = %d, clears = %v",
			observer.failures,
			probe.calls,
			validators.clears,
		)
	}
	probe.err = nil
	page.Batch.Document.DateConfidence = math.NaN()
	consumer.recordFetch(t.Context(), page)
	if observer.failures != 2 || probe.calls != 1 || len(validators.clears) != 1 {
		t.Fatalf(
			"identity failures = %d, calls = %d, clears = %v",
			observer.failures,
			probe.calls,
			validators.clears,
		)
	}
	page.Batch.Document.DateConfidence = 0
	consumer.recordFetch(t.Context(), page)
	if observer.failures != 2 || probe.calls != 2 || len(validators.clears) != 1 {
		t.Fatalf(
			"successful fetch: failures = %d, calls = %d, clears = %v",
			observer.failures,
			probe.calls,
			validators.clears,
		)
	}
}

func TestObservedFetchGroupPreparationFailureDoesNotClearValidators(t *testing.T) {
	for _, unchanged := range []bool{false, true} {
		t.Run(map[bool]string{false: "changed", true: "unchanged"}[unchanged], func(t *testing.T) {
			at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
			valid := unchangedDelivery("https://example.test/first", "profile", at)
			invalid := unchangedDelivery("https://example.test/second", "profile", at)
			invalid.Batch.Document.DateConfidence = math.NaN()
			recorder := &observedFetchProbe{unchangedFetchProbe: unchangedFetchProbe{
				err: errors.New("synthetic schedule failure"),
			}}
			validators := &validatorOrderRecorder{}
			consumer := &IngestConsumer{recorder: recorder, conditional: validators}
			record := consumer.recordFetchGroup
			if unchanged {
				record = consumer.recordUnchangedFetchGroup
			}
			if got := record(t.Context(), []IngestDelivery{valid, invalid}); len(got) != 0 ||
				recorder.calls != 0 || len(validators.clears) != 0 {
				t.Fatalf(
					"preparation: recorded = %v, calls = %d, clears = %v",
					got,
					recorder.calls,
					validators.clears,
				)
			}
			invalid.Batch.Document.DateConfidence = 0
			if got := record(t.Context(), []IngestDelivery{valid, invalid}); len(got) != 0 ||
				recorder.calls != 1 || len(validators.clears) != 2 {
				t.Fatalf(
					"schedule: recorded = %v, calls = %d, clears = %v",
					got,
					recorder.calls,
					validators.clears,
				)
			}
		})
	}
}

func TestUnchangedRecrawlRecordsEachCompletionRetry(t *testing.T) {
	run := newRevisionComparisonRun(t, comparingDocuments)
	probe := &unchangedProfileProbe{}
	run.consumer.RecordFetches(probe)
	profile := yagocrawlcontract.CrawlProfile{Handle: "profile", RecrawlIfOlder: time.Hour}
	first := absorbedRevisionFirstFetch
	run.history.revisions = []*yagocrawlcontract.DocumentRevision{nil}
	run.absorbWithProfile(t, "timetable", first, &profile)
	run.history.revisions = []*yagocrawlcontract.DocumentRevision{
		harborRevision("timetable", first),
	}
	run.history.completeErr = errors.New("history write failed")
	for attempt := 0; attempt < 2; attempt++ {
		run.absorbWithProfile(t, "timetable", first.Add(time.Hour), &profile)
		if run.acks != 1 || run.naks != attempt+1 || probe.calls != attempt+1 {
			t.Fatalf(
				"attempt %d: acks=%d naks=%d recorder calls=%d",
				attempt+1,
				run.acks,
				run.naks,
				probe.calls,
			)
		}
	}
	run.history.completeErr = nil
	run.absorbWithProfile(t, "timetable", first.Add(time.Hour), &profile)
	if run.acks != 2 || run.naks != 2 || probe.calls != 3 || len(probe.profiles) != 1 {
		t.Fatalf("recovered delivery: acks=%d naks=%d recorder=%+v", run.acks, run.naks, probe)
	}
}

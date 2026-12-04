package crawlresults_test

import (
	"context"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/crawlresults"
)

type scheduleObservation struct {
	url      string
	handle   string
	fetched  time.Time
	modified time.Time
}

type singleScheduleRecorder struct{ observations []scheduleObservation }

func (r *singleScheduleRecorder) RecordFetch(
	_ context.Context,
	url, handle string,
	fetched time.Time,
) error {
	r.observations = append(
		r.observations,
		scheduleObservation{url: url, handle: handle, fetched: fetched},
	)
	return nil
}

type hintedScheduleRecorder struct{ singleScheduleRecorder }

func (r *hintedScheduleRecorder) RecordFetchWithSourceModified(
	_ context.Context, url, handle string, fetched, modified time.Time,
) error {
	r.observations = append(
		r.observations,
		scheduleObservation{url: url, handle: handle, fetched: fetched, modified: modified},
	)
	return nil
}

type batchScheduleRecorder struct{ singleScheduleRecorder }

func (r *batchScheduleRecorder) RecordFetches(
	_ context.Context, urls, handles []string, fetched []time.Time,
) error {
	for index := range urls {
		r.observations = append(
			r.observations,
			scheduleObservation{url: urls[index], handle: handles[index], fetched: fetched[index]},
		)
	}
	return nil
}

type hintedBatchScheduleRecorder struct{ singleScheduleRecorder }

func (r *hintedBatchScheduleRecorder) RecordFetchesWithSourceModified(
	_ context.Context, urls, handles []string, fetched, modified []time.Time,
) error {
	for index := range urls {
		r.observations = append(
			r.observations,
			scheduleObservation{
				url:      urls[index],
				handle:   handles[index],
				fetched:  fetched[index],
				modified: modified[index],
			},
		)
	}
	return nil
}

type profileScheduleRecorder struct{ singleScheduleRecorder }

func (r *profileScheduleRecorder) RecordProfileFetch(
	_ context.Context,
	url string,
	profile yagocrawlcontract.CrawlProfile,
	fetched, modified time.Time,
) error {
	r.observations = append(
		r.observations,
		scheduleObservation{url: url, handle: profile.Handle, fetched: fetched, modified: modified},
	)
	return nil
}

func (r *profileScheduleRecorder) RecordProfileFetches(
	_ context.Context,
	urls []string,
	profiles []yagocrawlcontract.CrawlProfile,
	fetched, modified []time.Time,
) error {
	for index := range urls {
		r.observations = append(
			r.observations,
			scheduleObservation{
				url:      urls[index],
				handle:   profiles[index].Handle,
				fetched:  fetched[index],
				modified: modified[index],
			},
		)
	}
	return nil
}

func TestRedirectFetchRecorderUsesRequestedURLAtEverySeam(t *testing.T) {
	for _, grouped := range []bool{false, true} {
		for _, redirected := range []bool{false, true} {
			for _, kind := range []string{"single", "hinted", "batch", "hinted batch", "profile", "incomplete profile"} {
				name := kind
				if grouped {
					name += "/group"
				} else {
					name += "/one"
				}
				if redirected {
					name += "/redirect"
				} else {
					name += "/ordinary"
				}
				t.Run(
					name,
					func(t *testing.T) { verifyRedirectRecorderSeam(t, kind, grouped, redirected) },
				)
			}
		}
	}
}

func verifyRedirectRecorderSeam(t *testing.T, kind string, grouped, redirected bool) {
	t.Helper()
	var recorder crawlresults.FetchRecorder
	var observations *[]scheduleObservation
	switch kind {
	case "single":
		probe := &singleScheduleRecorder{}
		recorder, observations = probe, &probe.observations
	case "hinted":
		probe := &hintedScheduleRecorder{}
		recorder, observations = probe, &probe.observations
	case "batch":
		probe := &batchScheduleRecorder{}
		recorder, observations = probe, &probe.observations
	case "hinted batch":
		probe := &hintedBatchScheduleRecorder{}
		recorder, observations = probe, &probe.observations
	default:
		probe := &profileScheduleRecorder{}
		recorder, observations = probe, &probe.observations
	}
	stream := &fakeStream{out: make(chan crawlresults.IngestDelivery, 2)}
	consumer := crawlresults.NewIngestConsumer(
		stream,
		&recordingDocumentReceiver{},
		&recordingURLReceiver{},
		&recordingPostingReceiver{},
	)
	consumer.RecordFetches(recorder)
	batch := fetchDocBatch("https://example.test/target")
	batch.ProfileHandle = "lease-profile"
	batch.SourceModifiedAt = batch.Document.FetchedAt.Add(-time.Hour)
	if redirected {
		batch.RedirectSourceURL = "https://example.test/source"
	}
	profile := yagocrawlcontract.CrawlProfile{
		Handle:         batch.ProfileHandle,
		RecrawlIfOlder: time.Hour,
	}
	settled := make(chan string, 2)
	delivery := settlingDelivery(batch, settled)
	if kind == "profile" {
		delivery.CrawlProfile = &profile
	}
	stream.out <- delivery
	if grouped {
		stream.out <- settlingDelivery(metaOnlyBatch("https://example.test/companion"), settled)
	}
	stop := runEvidenceGroup(t, consumer)
	for range 1 + map[bool]int{false: 0, true: 1}[grouped] {
		if got := awaitSettlement(t, settled); got != "ack" {
			stop()
			t.Fatalf("settlement = %q", got)
		}
	}
	stop()
	wantURL := batch.SourceURL
	if redirected {
		wantURL = batch.RedirectSourceURL
	}
	if len(*observations) != 1 || (*observations)[0].url != wantURL ||
		(*observations)[0].handle != batch.ProfileHandle || !(*observations)[0].fetched.Equal(batch.Document.FetchedAt) {
		t.Fatalf(
			"observations = %+v, want %q under %q at %v",
			*observations,
			wantURL,
			batch.ProfileHandle,
			batch.Document.FetchedAt,
		)
	}
	if (kind == "hinted" || kind == "profile" || (kind == "hinted batch" && grouped && !redirected)) &&
		!(*observations)[0].modified.Equal(batch.SourceModifiedAt) {
		t.Fatalf("modified time = %v, want %v", (*observations)[0].modified, batch.SourceModifiedAt)
	}
}

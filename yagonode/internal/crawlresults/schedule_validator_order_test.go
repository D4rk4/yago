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

type validatorOrderRecorder struct {
	calls    []ResponseValidatorObservation
	clears   []ResponseValidatorObservation
	clearErr error
}

func (r *validatorOrderRecorder) RecordResponseValidators(
	_ context.Context,
	observation ResponseValidatorObservation,
) error {
	r.calls = append(r.calls, observation)
	return nil
}

func (*validatorOrderRecorder) RecordNotModifiedObservation(
	context.Context,
	NotModifiedObservation,
) (bool, error) {
	return false, nil
}

func (r *validatorOrderRecorder) ClearFailedScheduleValidators(
	_ context.Context,
	observation ResponseValidatorObservation,
) error {
	r.clears = append(r.clears, observation)
	return r.clearErr
}

func validatorObservationURLs(observations []ResponseValidatorObservation) []string {
	urls := make([]string, 0, len(observations))
	for _, observation := range observations {
		urls = append(urls, observation.SourceURL)
	}
	return urls
}

type individualScheduleRecorder struct {
	failedURL string
}

func (r individualScheduleRecorder) RecordFetch(
	_ context.Context,
	url, _ string,
	_ time.Time,
) error {
	if url == r.failedURL {
		return errors.New("synthetic schedule failure")
	}
	return nil
}

type legacyScheduleRecorder struct {
	fail bool
}

func (r legacyScheduleRecorder) RecordFetch(context.Context, string, string, time.Time) error {
	return nil
}

func (r legacyScheduleRecorder) RecordFetches(
	context.Context,
	[]string,
	[]string,
	[]time.Time,
) error {
	if r.fail {
		return errors.New("synthetic schedule failure")
	}
	return nil
}

type unchangedScheduleRecorder struct {
	failedURL string
	failBatch bool
}

func (r unchangedScheduleRecorder) RecordFetch(
	_ context.Context,
	url, _ string,
	_ time.Time,
) error {
	if url == r.failedURL {
		return errors.New("synthetic schedule failure")
	}
	return nil
}

func (r unchangedScheduleRecorder) RecordUnchangedFetches(
	context.Context,
	[]string,
	[]string,
	[]time.Time,
	[]time.Time,
) error {
	if r.failBatch {
		return errors.New("synthetic schedule failure")
	}
	return nil
}

func scheduleValidatorDelivery(url string, at time.Time, acks, naks *int) IngestDelivery {
	delivery := unchangedDelivery(url, "profile", at)
	delivery.Batch.ObservationID = url
	delivery.Batch.ObservedAt = at
	delivery.Batch.ResponseValidators = &yagocrawlcontract.HTTPValidators{ETag: `"valid"`}
	delivery.Ack = func(context.Context) error { *acks++; return nil }
	delivery.Nak = func(context.Context) error { *naks++; return nil }
	return delivery
}

func TestSingleFetchValidatorRequiresScheduleSuccess(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "failure"}[failed], func(t *testing.T) {
			acks, naks := 0, 0
			page := scheduleValidatorDelivery(
				"https://example.test/page",
				time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
				&acks,
				&naks,
			)
			recorder := individualScheduleRecorder{}
			if failed {
				recorder.failedURL = page.Batch.SourceURL
			}
			validators := &validatorOrderRecorder{}
			consumer := NewIngestConsumer(
				nil,
				nil,
				observationURLReceiver{},
				observationPostingReceiver{},
			)
			consumer.RecordFetches(recorder)
			consumer.RecordConditionalRecrawl(validators)
			consumer.absorbTail(t.Context(), page)
			want, wantClears := 1, 0
			if failed {
				want, wantClears = 0, 1
			}
			if len(validators.calls) != want || len(validators.clears) != wantClears || acks != 1 ||
				naks != 0 {
				t.Fatalf(
					"validator calls = %v, clears = %v, acks = %d, naks = %d",
					validators.calls,
					validators.clears,
					acks,
					naks,
				)
			}
			if failed && validators.clears[0].SourceURL != page.Batch.SourceURL {
				t.Fatalf("cleared observation = %+v", validators.clears[0])
			}
		})
	}
}

func TestGroupedFetchValidatorRequiresScheduleSuccess(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "failure"}[failed], func(t *testing.T) {
			acks, naks := 0, 0
			at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
			first := scheduleValidatorDelivery("https://example.test/first", at, &acks, &naks)
			second := scheduleValidatorDelivery("https://example.test/second", at, &acks, &naks)
			recorder := &observedFetchProbe{}
			if failed {
				recorder.err = errors.New("synthetic schedule failure")
			}
			validators := &validatorOrderRecorder{}
			consumer := NewIngestConsumer(
				nil,
				nil,
				observationURLReceiver{},
				observationPostingReceiver{},
			)
			consumer.RecordFetches(recorder)
			consumer.RecordConditionalRecrawl(validators)
			consumer.absorbTailGroup(t.Context(), []IngestDelivery{first, second})
			want := []string{first.Batch.SourceURL, second.Batch.SourceURL}
			wantClears := []string{}
			if failed {
				want, wantClears = wantClears, want
			}
			if got := validatorObservationURLs(validators.calls); !reflect.DeepEqual(got, want) {
				t.Fatalf("validator URLs = %v, want %v", got, want)
			}
			if got := validatorObservationURLs(
				validators.clears,
			); !reflect.DeepEqual(got, wantClears) || acks != 2 ||
				naks != 0 {
				t.Fatalf(
					"cleared URLs = %v, want %v, acks = %d, naks = %d",
					got,
					wantClears,
					acks,
					naks,
				)
			}
		})
	}
}

func TestLegacyBatchScheduleFailureClearsOnlyAttemptedPages(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "failure"}[failed], func(t *testing.T) {
			at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
			first := unchangedDelivery("https://example.test/first", "profile", at)
			second := unchangedDelivery("https://example.test/second", "profile", at)
			missingURL := first
			missingURL.Batch.SourceURL = ""
			missingDocument := first
			missingDocument.Batch.Document = yagocrawlcontract.DocumentIngest{}
			missingTime := first
			missingTime.Batch.Document.FetchedAt = time.Time{}
			group := []IngestDelivery{missingURL, first, missingDocument, second, missingTime}
			original := append([]IngestDelivery(nil), group...)
			validators := &validatorOrderRecorder{}
			consumer := &IngestConsumer{
				recorder:    legacyScheduleRecorder{fail: failed},
				conditional: validators,
			}
			recorded := consumer.recordFetchGroup(t.Context(), group)
			want := []string{}
			if failed {
				want = []string{first.Batch.SourceURL, second.Batch.SourceURL}
			}
			if got := validatorObservationURLs(validators.clears); !reflect.DeepEqual(got, want) {
				t.Fatalf("cleared URLs = %v, want %v", got, want)
			}
			if (recorded == nil) != failed || !reflect.DeepEqual(group, original) {
				t.Fatalf(
					"recorded = %v, group changed = %t",
					recorded,
					!reflect.DeepEqual(group, original),
				)
			}
		})
	}
}

func TestIndividualScheduleFailureDoesNotSuppressOtherValidators(t *testing.T) {
	acks, naks := 0, 0
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	first := scheduleValidatorDelivery("https://example.test/first", at, &acks, &naks)
	second := scheduleValidatorDelivery("https://example.test/second", at, &acks, &naks)
	validators := &validatorOrderRecorder{}
	consumer := NewIngestConsumer(nil, nil, observationURLReceiver{}, observationPostingReceiver{})
	consumer.RecordFetches(individualScheduleRecorder{failedURL: first.Batch.SourceURL})
	consumer.RecordConditionalRecrawl(validators)
	consumer.absorbTailGroup(t.Context(), []IngestDelivery{first, second})
	if len(validators.calls) != 1 || validators.calls[0].SourceURL != second.Batch.SourceURL ||
		len(validators.clears) != 1 || validators.clears[0].SourceURL != first.Batch.SourceURL ||
		acks != 2 || naks != 0 {
		t.Fatalf(
			"validator calls = %v, clears = %v, acks = %d, naks = %d",
			validators.calls,
			validators.clears,
			acks,
			naks,
		)
	}
}

func TestUnchangedFetchValidatorRequiresItsScheduleSuccess(t *testing.T) {
	for _, test := range []struct {
		name         string
		failRedirect bool
		failBatch    bool
		want         []string
		wantClears   []string
	}{
		{"both succeed", false, false, []string{"https://example.test/requested", "https://example.test/ordinary"}, []string{}},
		{"redirect fails", true, false, []string{"https://example.test/ordinary"}, []string{"https://example.test/requested"}},
		{"batch fails", false, true, []string{"https://example.test/requested"}, []string{"https://example.test/ordinary"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			acks, naks := 0, 0
			at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
			redirect := scheduleValidatorDelivery("https://example.test/target", at, &acks, &naks)
			redirect.Batch.RedirectSourceURL = "https://example.test/requested"
			ordinary := scheduleValidatorDelivery("https://example.test/ordinary", at, &acks, &naks)
			recorder := unchangedScheduleRecorder{failBatch: test.failBatch}
			if test.failRedirect {
				recorder.failedURL = redirect.Batch.RedirectSourceURL
			}
			validators := &validatorOrderRecorder{}
			consumer := NewIngestConsumer(
				nil,
				nil,
				observationURLReceiver{},
				observationPostingReceiver{},
			)
			consumer.RecordFetches(recorder)
			consumer.RecordConditionalRecrawl(validators)
			consumer.acknowledgeUnchangedRecrawls(t.Context(), []IngestDelivery{redirect, ordinary})
			urls := validatorObservationURLs(validators.calls)
			clears := validatorObservationURLs(validators.clears)
			if !reflect.DeepEqual(urls, test.want) || !reflect.DeepEqual(clears, test.wantClears) ||
				acks != 2 ||
				naks != 0 {
				t.Fatalf(
					"validator URLs = %v, clears = %v, acks = %d, naks = %d; want %v, %v",
					urls,
					clears,
					acks,
					naks,
					test.want,
					test.wantClears,
				)
			}
		})
	}
}

func TestFailedScheduleClearIsBestEffort(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	first := unchangedDelivery("https://example.test/first", "profile", at)
	second := unchangedDelivery("https://example.test/second", "profile", at)
	invalid := first
	invalid.Batch.Document.DateConfidence = math.NaN()
	validators := &validatorOrderRecorder{clearErr: errors.New("synthetic clear failure")}
	consumer := &IngestConsumer{conditional: validators}
	consumer.clearFailedScheduleValidators(t.Context(), []IngestDelivery{invalid, first, second})
	want := []string{first.Batch.SourceURL, second.Batch.SourceURL}
	if got := validatorObservationURLs(validators.clears); !reflect.DeepEqual(got, want) {
		t.Fatalf("cleared URLs = %v, want %v", got, want)
	}
	consumer.conditional = unconditionalRecrawl{}
	consumer.clearFailedScheduleValidators(t.Context(), []IngestDelivery{first})
}

func TestRedirectScheduleOnlyValidatorRequiresScheduleSuccess(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "failure"}[failed], func(t *testing.T) {
			checkRedirectScheduleOnlyValidators(t, failed)
		})
	}
}

func checkRedirectScheduleOnlyValidators(t *testing.T, failed bool) {
	t.Helper()
	history, _ := openCompletionHistory(t)
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	acks, naks := 0, 0
	page := scheduleValidatorDelivery("https://example.test/target", at, &acks, &naks)
	page.Batch.RedirectSourceURL = "https://example.test/requested"
	newer := historyBatch("newer", at.Add(time.Hour))
	newer.SourceURL = page.Batch.SourceURL
	if err := history.Complete(t.Context(), []yagocrawlcontract.IngestBatch{newer}); err != nil {
		t.Fatal(err)
	}
	recorder := individualScheduleRecorder{}
	if failed {
		recorder.failedURL = page.Batch.RedirectSourceURL
	}
	validators := &validatorOrderRecorder{}
	consumer := NewIngestConsumer(nil, nil, observationURLReceiver{}, observationPostingReceiver{})
	consumer.OrderObservations(history)
	consumer.RecordFetches(recorder)
	consumer.RecordConditionalRecrawl(validators)
	consumer.absorb(t.Context(), page)
	want, wantClears := 1, 0
	if failed {
		want, wantClears = 0, 1
	}
	if len(validators.calls) != want || len(validators.clears) != wantClears || acks != 1 ||
		naks != 0 {
		t.Fatalf(
			"validator calls = %v, clears = %v, acks = %d, naks = %d",
			validators.calls,
			validators.clears,
			acks,
			naks,
		)
	}
	if failed &&
		(!validators.clears[0].Redirected || validators.clears[0].SourceURL != page.Batch.RedirectSourceURL) {
		t.Fatalf("redirect clear = %+v", validators.clears[0])
	}
	if want == 1 &&
		(!validators.calls[0].Redirected || validators.calls[0].SourceURL != page.Batch.RedirectSourceURL) {
		t.Fatalf("redirect validator observation = %+v", validators.calls[0])
	}
}

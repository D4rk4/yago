package yagonode

import (
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/crawlresults"
	"github.com/D4rk4/yago/yagonode/internal/observationorder"
)

func validatedConditionalFetch(at time.Time) crawlresults.ObservedFetch {
	validators := validatedResponseValidatorObservation()
	validators.ObservedAt = at

	return crawlresults.ObservedFetch{
		URL:           conditionalPageURL,
		ProfileHandle: "handle-a",
		Profile: &yagocrawlcontract.CrawlProfile{
			Handle: "handle-a", RecrawlIfOlder: time.Hour,
		},
		FetchedAt:   at,
		Observation: observationorder.Observation{ObservedAt: at},
		Validators:  validators,
	}
}

func TestValidatedFetchSchedulesThePageAndBindsItsValidators(t *testing.T) {
	later := conditionalBase.Add(30 * time.Minute)
	for _, test := range []struct {
		name      string
		documents scriptedDocumentDirectory
		change    func(*crawlresults.ResponseValidatorObservation)
		bound     bool
	}{
		{
			name:      "accepted document",
			documents: scriptedDocumentDirectory{document: storedConditionalDocument(), found: true},
			bound:     true,
		},
		{name: "missing document"},
		{
			name:      "unreadable document",
			documents: scriptedDocumentDirectory{err: errStoredDocumentUnreadable},
		},
		{
			name:      "other content",
			documents: scriptedDocumentDirectory{document: storedConditionalDocument(), found: true},
			change: func(o *crawlresults.ResponseValidatorObservation) {
				o.ContentHash = "sha256:other"
			},
		},
		{
			name:      "redirect",
			documents: scriptedDocumentDirectory{document: storedConditionalDocument(), found: true},
			change:    func(o *crawlresults.ResponseValidatorObservation) { o.Redirected = true },
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			conditional, _ := boundConditionalRecrawl(t, test.documents)
			fetch := validatedConditionalFetch(later)
			if test.change != nil {
				test.change(&fetch.Validators)
			}
			if err := newValidatedRecrawlFetchRecorder(conditional).RecordValidatedFetches(
				t.Context(), []crawlresults.ObservedFetch{fetch}, true,
			); err != nil {
				t.Fatal(err)
			}
			binding, bound, err := conditional.frontier.ValidatorBinding(
				t.Context(), conditionalPageURL,
			)
			if err != nil || bound != test.bound || (bound && !binding.ObservedAt.Equal(later)) {
				t.Fatalf("binding = %+v, present = %v, error = %v", binding, bound, err)
			}
			due, err := conditional.frontier.ClaimDue(t.Context(), later.Add(90*time.Minute), 10)
			if err != nil || len(due) != 1 {
				t.Fatalf("due = %+v, error = %v", due, err)
			}
		})
	}
}

func TestValidatedFetchReportsAnUnavailableSchedule(t *testing.T) {
	conditional, storage := boundConditionalRecrawl(t, scriptedDocumentDirectory{})
	if err := storage.Close(); err != nil {
		t.Fatal(err)
	}
	if err := newValidatedRecrawlFetchRecorder(conditional).RecordValidatedFetches(
		t.Context(),
		[]crawlresults.ObservedFetch{validatedConditionalFetch(conditionalBase.Add(time.Hour))},
		true,
	); err == nil {
		t.Fatal("unavailable schedule was accepted")
	}
}

package recrawlfrontier

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/observationorder"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type updateCountingEngine struct {
	*ctrlEngine
	updates int
}

func (e *updateCountingEngine) Update(
	ctx context.Context,
	apply func(vault.EngineTxn) error,
) error {
	e.updates++

	return e.ctrlEngine.Update(ctx, apply)
}

func openCountedFrontier(t *testing.T) (*Frontier, *updateCountingEngine) {
	t.Helper()
	engine := &updateCountingEngine{ctrlEngine: newCtrlEngine()}
	storage, err := vault.New(engine)
	if err != nil {
		t.Fatal(err)
	}
	frontier, err := Open(storage)
	if err != nil {
		t.Fatal(err)
	}

	return frontier, engine
}

func bindingAt(at time.Time, tag string) *ValidatorBinding {
	binding := usableBinding()
	binding.ObservedAt = at
	binding.Validators.ETag = tag

	return &binding
}

func observedPage(
	handle string,
	at time.Time,
	binding *ValidatorBinding,
) ObservedFetches {
	return ObservedFetches{
		URLs:              []string{validatedPageURL},
		ProfileHandles:    []string{handle},
		FetchedAt:         []time.Time{at},
		SourceModifiedAt:  []time.Time{{}},
		Observations:      []observationorder.Observation{{ObservedAt: at}},
		ValidatorBindings: []*ValidatorBinding{binding},
		Unchanged:         true,
	}
}

func TestScheduleAndValidatorsOfAGroupShareOneTransaction(t *testing.T) {
	frontier, engine := openCountedFrontier(t)
	profile := profileWithRecrawl("Group", time.Hour)
	fetches := ObservedFetches{Unchanged: true}
	for page := range 16 {
		binding := bindingAt(testBase, `"group"`)
		binding.DocumentURL = fmt.Sprintf("https://a.example/page-%d", page)
		fetches.URLs = append(fetches.URLs, binding.DocumentURL)
		fetches.ProfileHandles = append(fetches.ProfileHandles, profile.Handle)
		fetches.Profiles = append(fetches.Profiles, profile)
		fetches.FetchedAt = append(fetches.FetchedAt, testBase)
		fetches.SourceModifiedAt = append(fetches.SourceModifiedAt, time.Time{})
		fetches.Observations = append(
			fetches.Observations, observationorder.Observation{ObservedAt: testBase},
		)
		fetches.ValidatorBindings = append(fetches.ValidatorBindings, binding)
	}
	const profileAndScheduleTransactions = 2
	for _, step := range []string{"new profile", "stored profile"} {
		engine.updates = 0
		if err := frontier.RecordObservedFetches(t.Context(), fetches); err != nil {
			t.Fatal(err)
		}
		if engine.updates != profileAndScheduleTransactions {
			t.Fatalf("%s: transactions = %d", step, engine.updates)
		}
		for index, url := range fetches.URLs {
			binding, found, err := frontier.ValidatorBinding(t.Context(), url)
			if err != nil || !found || binding != *fetches.ValidatorBindings[index] {
				t.Fatalf("binding of %s = %+v, %v, %v", url, binding, found, err)
			}
		}
	}
}

func TestCombinedValidatorWriteMatchesTheSeparateWrites(t *testing.T) {
	for _, test := range []struct {
		name  string
		page  ObservedFetches
		bound string
	}{
		{"newer page", observedPage(
			"handle-a", testBase.Add(time.Hour), bindingAt(testBase.Add(time.Hour), `"new"`),
		), `"new"`},
		{"equal page", observedPage(
			"handle-a", testBase, bindingAt(testBase, `"repaired"`),
		), `"repaired"`},
		{"older page", observedPage(
			"handle-a", testBase.Add(-time.Hour), bindingAt(testBase.Add(-time.Hour), `"old"`),
		), `"first"`},
		{"unknown profile", observedPage(
			"unknown", testBase.Add(time.Hour), bindingAt(testBase.Add(time.Hour), `"new"`),
		), `"new"`},
		{"redirect", observedPage(
			"handle-a", testBase.Add(time.Hour), &ValidatorBinding{},
		), ""},
		{"page without validators", observedPage(
			"handle-a", testBase.Add(time.Hour), nil,
		), ""},
		{"older page without validators", observedPage(
			"handle-a", testBase.Add(-time.Hour), nil,
		), `"first"`},
		{"profile without refresh", observedPage(
			"handle-off", testBase.Add(time.Hour), bindingAt(testBase.Add(time.Hour), `"new"`),
		), ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			combined, combinedEngine := boundProfileFrontier(t)
			if err := combined.RecordObservedFetches(t.Context(), test.page); err != nil {
				t.Fatal(err)
			}
			separate, separateEngine := boundProfileFrontier(t)
			recordThenBind(t, separate, test.page)
			if !reflect.DeepEqual(combinedEngine.buckets, separateEngine.buckets) {
				t.Fatalf(
					"combined = %s, separate = %s",
					storedScheduleBytes(t, combinedEngine), storedScheduleBytes(t, separateEngine),
				)
			}
			stored, found := mustBinding(t, combined)
			if found != (test.bound != "") || stored.Validators.ETag != test.bound {
				t.Fatalf("binding = %+v, present = %v, want %s", stored, found, test.bound)
			}
		})
	}
}

func recordThenBind(t *testing.T, frontier *Frontier, page ObservedFetches) {
	t.Helper()
	binding := page.ValidatorBindings[0]
	page.ValidatorBindings = nil
	if err := frontier.RecordObservedFetches(t.Context(), page); err != nil {
		t.Fatal(err)
	}
	if binding == nil {
		return
	}
	if err := frontier.BindHTTPValidators(
		t.Context(), validatedPageURL, *binding, page.Observations[0].ObservedAt, "",
	); err != nil {
		t.Fatal(err)
	}
}

func boundProfileFrontier(t *testing.T) (*Frontier, *ctrlEngine) {
	t.Helper()
	frontier, engine := boundFrontier(t)
	for handle, interval := range map[string]time.Duration{"handle-a": time.Hour, "handle-off": 0} {
		if err := frontier.RecordProfile(
			t.Context(),
			yagocrawlcontract.CrawlProfile{Handle: handle, RecrawlIfOlder: interval},
			yagocrawlcontract.CrawlOrderPriorityNormal,
		); err != nil {
			t.Fatal(err)
		}
	}

	return frontier, engine
}

func TestFailedValidatorWriteLeavesNoSchedule(t *testing.T) {
	frontier, engine := boundProfileFrontier(t)
	before := snapshotCtrl(engine.buckets)
	engine.failPut[recordBucket] = true
	later := testBase.Add(time.Hour)
	page := observedPage("unknown", later, bindingAt(later, `"new"`))
	page.URLs = append(page.URLs, "https://a.example/other")
	page.ProfileHandles = append(page.ProfileHandles, "handle-off")
	page.FetchedAt = append(page.FetchedAt, testBase)
	page.SourceModifiedAt = append(page.SourceModifiedAt, time.Time{})
	page.Observations = append(
		page.Observations, observationorder.Observation{ObservedAt: testBase},
	)
	page.ValidatorBindings = append(page.ValidatorBindings, nil)
	if err := frontier.RecordObservedFetches(t.Context(), page); err == nil {
		t.Fatal("failed validator write was accepted")
	}
	if !reflect.DeepEqual(engine.buckets, before) {
		t.Fatal("failed validator write changed the schedule")
	}
}

func TestObservedFetchesRefuseMismatchedValidatorBindings(t *testing.T) {
	frontier, engine := boundProfileFrontier(t)
	before := snapshotCtrl(engine.buckets)
	page := observedPage("handle-a", testBase.Add(time.Hour), nil)
	page.ValidatorBindings = append(page.ValidatorBindings, nil)
	if err := frontier.RecordObservedFetches(t.Context(), page); err == nil {
		t.Fatal("mismatched validator bindings were accepted")
	}
	if !reflect.DeepEqual(engine.buckets, before) {
		t.Fatal("mismatched validator bindings changed the schedule")
	}
}

package yagonode

import (
	"fmt"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
)

func TestRecrawlWatermarkKeepsNewerNotModifiedAcrossSeparateRetry(t *testing.T) {
	group := openGroupedConditionalRecrawl(t)
	settled := make(chan string, 2)
	full, notModified := groupedRetryDeliveries(group, false, settled)
	group.stream.out <- notModified
	assertConditionalRetrySettlement(t, group.consumer, settled, "recorded")
	group.stream.out <- full
	assertConditionalRetrySettlement(t, group.consumer, settled, "ack")
	group.stream.out <- notModified
	assertConditionalRetrySettlement(t, group.consumer, settled, "recorded")

	binding, found, err := group.frontier.ValidatorBinding(t.Context(), full.Batch.SourceURL)
	if err != nil || !found || !binding.ObservedAt.Equal(notModified.Batch.ObservedAt) ||
		binding.Validators.ETag != `"newer"` {
		t.Fatalf("binding = %+v, present = %t, error = %v", binding, found, err)
	}
	dueAt := notModified.Batch.ObservedAt.Add(90 * time.Minute)
	for _, check := range []struct {
		at   time.Time
		want int
	}{
		{dueAt.Add(-time.Nanosecond), 0},
		{dueAt, 1},
	} {
		due, err := group.frontier.ClaimDue(t.Context(), check.at, 10)
		if err != nil || len(due) != check.want {
			t.Fatalf("due at %v = %+v, error = %v, want %d", check.at, due, err, check.want)
		}
	}
}

func TestRecrawlWatermarkConfirmsEqualTimeNotModifiedWithNewIDs(t *testing.T) {
	group := openGroupedConditionalRecrawl(t)
	settled := make(chan string, 1)
	page := groupedNotModifiedDelivery(group.revision, group.profile.Handle, settled)
	page.Batch.ObservedAt = conditionalBase.Add(time.Hour)
	page.CrawlProfile = &group.profile
	for _, check := range []struct {
		id   string
		want string
	}{
		{"middle", "recorded"},
		{"z-newer", "recorded"},
		{"a-older", "recorded"},
		{"z-newer", "recorded"},
	} {
		page.Batch.ObservationID = check.id
		group.stream.out <- page
		assertConditionalRetrySettlement(t, group.consumer, settled, check.want)
	}
	dueAt := page.Batch.ObservedAt.Add(90 * time.Minute)
	for _, check := range []struct {
		at   time.Time
		want int
	}{
		{dueAt.Add(-time.Nanosecond), 0},
		{dueAt, 1},
	} {
		due, err := group.frontier.ClaimDue(t.Context(), check.at, 10)
		if err != nil || len(due) != check.want {
			t.Fatalf("due at %v = %+v, error = %v, want %d", check.at, due, err, check.want)
		}
	}
}

func TestRecrawlWatermarkResetsForEqualTimeHigherIDFullFetch(t *testing.T) {
	group := openGroupedConditionalRecrawl(t)
	settled := make(chan string, 1)
	page := groupedNotModifiedDelivery(group.revision, group.profile.Handle, settled)
	page.Batch.ObservedAt = conditionalBase.Add(time.Hour)
	page.Batch.ObservationID = "middle"
	page.CrawlProfile = &group.profile
	group.stream.out <- page
	assertConditionalRetrySettlement(t, group.consumer, settled, "recorded")

	full := runtimeRedirectBatch(page.Batch.SourceURL, "changed", page.Batch.ObservedAt)
	full.ObservationID = "z-newer"
	full.Document.FetchedAt = full.ObservedAt.Add(time.Minute)
	full.ProfileHandle = group.profile.Handle
	full.ResponseValidators = firstValidators()
	delivery := redirectSettlingDelivery(full, settled)
	delivery.CrawlProfile = &group.profile
	group.stream.out <- delivery
	assertConditionalRetrySettlement(t, group.consumer, settled, "ack")

	binding, found, err := group.frontier.ValidatorBinding(t.Context(), full.SourceURL)
	if err != nil || !found || !binding.ObservedAt.Equal(full.ObservedAt) ||
		binding.Revision.ContentHash != full.Document.ContentHash {
		t.Fatalf("binding = %+v, present = %t, error = %v", binding, found, err)
	}
	dueAt := full.Document.FetchedAt.Add(time.Hour)
	for _, check := range []struct {
		at   time.Time
		want int
	}{
		{dueAt.Add(-time.Nanosecond), 0},
		{dueAt, 1},
	} {
		due, err := group.frontier.ClaimDue(t.Context(), check.at, 10)
		if err != nil || len(due) != check.want {
			t.Fatalf("due at %v = %+v, error = %v, want %d", check.at, due, err, check.want)
		}
	}
}

func TestRecrawlWatermarkIgnoresEqualTimeLowerIDFullFetch(t *testing.T) {
	group := openGroupedConditionalRecrawl(t)
	settled := make(chan string, 1)
	page := groupedNotModifiedDelivery(group.revision, group.profile.Handle, settled)
	page.Batch.ObservedAt = conditionalBase.Add(time.Hour)
	page.Batch.ObservationID = "middle"
	page.CrawlProfile = &group.profile
	group.stream.out <- page
	assertConditionalRetrySettlement(t, group.consumer, settled, "recorded")

	full := runtimeRedirectBatch(page.Batch.SourceURL, "changed", page.Batch.ObservedAt)
	full.ObservationID = "a-older"
	full.ProfileHandle = group.profile.Handle
	full.ResponseValidators = firstValidators()
	delivery := redirectSettlingDelivery(full, settled)
	delivery.CrawlProfile = &group.profile
	group.stream.out <- delivery
	assertConditionalRetrySettlement(t, group.consumer, settled, "ack")

	dueAt := page.Batch.ObservedAt.Add(90 * time.Minute)
	for _, check := range []struct {
		at   time.Time
		want int
	}{
		{dueAt.Add(-time.Nanosecond), 0},
		{dueAt, 1},
	} {
		due, err := group.frontier.ClaimDue(t.Context(), check.at, 10)
		if err != nil || len(due) != check.want {
			t.Fatalf("due at %v = %+v, error = %v, want %d", check.at, due, err, check.want)
		}
	}
}

func TestRecrawlWatermarkOrdersRedirectClearsAndLegacyTimes(t *testing.T) {
	for _, test := range []struct {
		name        string
		observed    time.Time
		fetched     time.Time
		id          string
		wantBinding bool
	}{
		{"older time", conditionalBase.Add(-time.Second), conditionalBase.Add(time.Hour), "z", true},
		{"lower ID", conditionalBase, conditionalBase.Add(time.Hour), "a", true},
		{"higher ID", conditionalBase, conditionalBase.Add(time.Hour), "z", false},
		{"legacy fetched time", time.Time{}, conditionalBase.Add(time.Hour), "legacy", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			group := openGroupedConditionalRecrawl(t)
			const source = "https://example.test/requested"
			binding, found, err := group.frontier.ValidatorBinding(t.Context(), source)
			if err != nil || !found {
				t.Fatalf("initial binding = %+v, present = %v, error = %v", binding, found, err)
			}
			if err := group.frontier.BindHTTPValidators(
				t.Context(),
				source,
				binding,
				conditionalBase,
				"middle",
			); err != nil {
				t.Fatal(err)
			}
			batch := runtimeRedirectBatch("https://example.test/target", "redirect", test.fetched)
			batch.RedirectSourceURL = source
			batch.ProfileHandle = group.profile.Handle
			batch.ObservedAt = test.observed
			batch.ObservationID = test.id
			settled := make(chan string, 1)
			delivery := redirectSettlingDelivery(batch, settled)
			delivery.CrawlProfile = &group.profile
			group.stream.out <- delivery
			assertConditionalRetrySettlement(t, group.consumer, settled, "ack")
			got, found, err := group.frontier.ValidatorBinding(t.Context(), source)
			if err != nil || found != test.wantBinding {
				t.Fatalf("binding = %+v, present = %v, error = %v", got, found, err)
			}
		})
	}
}

func TestGroupedDuplicateNotModifiedWithRedirectIdentitySettles(t *testing.T) {
	group := openGroupedConditionalRecrawl(t)
	settled := make(chan string, 2)
	page := groupedNotModifiedDelivery(group.revision, group.profile.Handle, settled)
	page.Batch.RedirectSourceURL = "https://example.test/other"
	page.CrawlProfile = &group.profile
	group.stream.out <- page
	group.stream.out <- page
	stop := runRedirectConsumer(t, group.consumer)
	for range 2 {
		if outcome := awaitRedirectSettlement(t, settled); outcome != "recorded" {
			stop()
			t.Fatalf("duplicate settlement = %q, want recorded", outcome)
		}
	}
	stop()
	dueAt := page.Batch.ObservedAt.Add(90 * time.Minute)
	if due, err := group.frontier.ClaimDue(
		t.Context(),
		dueAt.Add(-time.Nanosecond),
		1,
	); err != nil ||
		len(due) != 0 {
		t.Fatalf("early due = %+v, error = %v", due, err)
	}
	if due, err := group.frontier.ClaimDue(t.Context(), dueAt, 1); err != nil || len(due) != 1 {
		t.Fatalf("due = %+v, error = %v", due, err)
	}
}

func TestDisabledFullFetchSupersedesOlderEnabledObservations(t *testing.T) {
	for _, disabledRedirect := range []bool{false, true} {
		for _, olderRedirect := range []bool{false, true} {
			name := fmt.Sprintf(
				"disabledRedirect=%t/olderRedirect=%t",
				disabledRedirect,
				olderRedirect,
			)
			t.Run(name, func(t *testing.T) {
				verifyDisabledFullFetchOrdering(t, disabledRedirect, olderRedirect)
			})
		}
	}
}

func verifyDisabledFullFetchOrdering(t *testing.T, disabledRedirect, olderRedirect bool) {
	t.Helper()
	group := openGroupedConditionalRecrawl(t)
	const source = "https://example.test/requested"
	const disabledTarget = "https://example.test/disabled-target"
	const olderTarget = "https://example.test/older-target"
	disabled := group.profile
	disabled.RecrawlIfOlder = 0
	settled := make(chan string, 1)
	latest := runtimeRedirectBatch(source, "disabled", conditionalBase.Add(2*time.Hour))
	if disabledRedirect {
		latest = runtimeRedirectBatch(disabledTarget, "disabled", latest.ObservedAt)
		latest.RedirectSourceURL = source
	}
	latest.ProfileHandle = group.profile.Handle
	delivery := redirectSettlingDelivery(latest, settled)
	delivery.CrawlProfile = &disabled
	group.stream.out <- delivery
	assertConditionalRetrySettlement(t, group.consumer, settled, "ack")

	older := runtimeRedirectBatch(source, "older", conditionalBase.Add(time.Hour))
	if olderRedirect {
		older = runtimeRedirectBatch(olderTarget, "older", older.ObservedAt)
		older.RedirectSourceURL = source
	}
	older.ProfileHandle = group.profile.Handle
	older.ResponseValidators = firstValidators()
	delivery = redirectSettlingDelivery(older, settled)
	delivery.CrawlProfile = &group.profile
	group.stream.out <- delivery
	assertConditionalRetrySettlement(t, group.consumer, settled, "ack")

	wantSource := latest.Document.ContentHash
	if disabledRedirect {
		wantSource = group.revision.ContentHash
	}
	stored, found, err := group.directory.Document(t.Context(), source)
	if err != nil || !found || stored.ContentHash != wantSource {
		t.Fatalf(
			"source after older observation = %+v, present = %t, error = %v",
			stored,
			found,
			err,
		)
	}
	if olderRedirect {
		stored, found, err = group.directory.Document(t.Context(), olderTarget)
		if err != nil || found {
			t.Fatalf("older redirect target = %+v, present = %t, error = %v", stored, found, err)
		}
	}
	if due, err := group.frontier.ClaimDue(
		t.Context(),
		conditionalBase.Add(365*24*time.Hour),
		10,
	); err != nil ||
		len(due) != 0 {
		t.Fatalf("disabled schedule = %+v, error = %v", due, err)
	}
	if binding, found, err := group.frontier.ValidatorBinding(
		t.Context(),
		source,
	); err != nil ||
		found {
		t.Fatalf("disabled binding = %+v, present = %t, error = %v", binding, found, err)
	}

	assertNewerEnabledFetch(t, group, settled)
}

func assertNewerEnabledFetch(t *testing.T, group groupedConditionalRecrawl, settled chan string) {
	t.Helper()
	const source = "https://example.test/requested"
	newer := runtimeRedirectBatch(source, "newer", conditionalBase.Add(3*time.Hour))
	newer.ProfileHandle = group.profile.Handle
	newer.ResponseValidators = firstValidators()
	delivery := redirectSettlingDelivery(newer, settled)
	delivery.CrawlProfile = &group.profile
	group.stream.out <- delivery
	assertConditionalRetrySettlement(t, group.consumer, settled, "ack")
	stored, found, err := group.directory.Document(t.Context(), source)
	if err != nil || !found || stored.ContentHash != newer.Document.ContentHash {
		t.Fatalf("newer source = %+v, present = %t, error = %v", stored, found, err)
	}
	if due, err := group.frontier.ClaimDue(
		t.Context(),
		newer.Document.FetchedAt.Add(time.Hour),
		10,
	); err != nil || len(due) != 1 ||
		due[0].URL != source {
		t.Fatalf("newer schedule = %+v, error = %v", due, err)
	}
}

func TestDisabledNotModifiedSupersedesOlderFullFetchAcrossRetries(t *testing.T) {
	group := openGroupedConditionalRecrawl(t)
	disabled := group.profile
	disabled.RecrawlIfOlder = 0
	if err := group.frontier.RecordProfile(
		t.Context(), disabled, yagocrawlcontract.CrawlOrderPriorityNormal,
	); err != nil {
		t.Fatal(err)
	}
	settled := make(chan string, 1)
	full, notModified := groupedRetryDeliveries(group, true, settled)
	group.stream.out <- notModified
	assertConditionalRetrySettlement(t, group.consumer, settled, "recorded")
	group.stream.out <- full
	assertConditionalRetrySettlement(t, group.consumer, settled, "ack")

	publisher := &capturingPublisher{}
	sweeper := recrawlSweeper{
		frontier:  group.frontier,
		publisher: publisher,
		backlog:   publisher,
		conditional: conditionalRecrawl{
			frontier:  group.frontier,
			documents: scriptedDocumentDirectory{},
		},
		mint:  func() []byte { return []byte("test") },
		now:   func() time.Time { return full.Batch.Document.FetchedAt.Add(time.Hour) },
		batch: 1,
	}
	sweeper.sweepOnce(t.Context())
	orders := publisher.snapshot()
	if len(orders) != 0 {
		t.Fatalf("disabled profile orders = %+v, want none", orders)
	}
	stored, found, err := group.directory.Document(t.Context(), full.Batch.SourceURL)
	if err != nil || !found || stored.ContentHash != group.revision.ContentHash ||
		!stored.FetchedAt.Equal(group.revision.FetchedAt) {
		t.Fatalf("stored document = %+v, present = %t, error = %v", stored, found, err)
	}
	stillDue, err := group.frontier.ClaimDue(
		t.Context(),
		full.Batch.Document.FetchedAt.Add(2*time.Hour),
		10,
	)
	if err != nil || len(stillDue) != 0 {
		t.Fatalf("disabled schedule = %+v, error = %v", stillDue, err)
	}
	later := runtimeRedirectBatch(
		full.Batch.SourceURL,
		"disabled",
		full.Batch.ObservedAt.Add(3*time.Hour),
	)
	later.ProfileHandle = disabled.Handle
	delivery := redirectSettlingDelivery(later, settled)
	delivery.CrawlProfile = &disabled
	group.stream.out <- delivery
	assertConditionalRetrySettlement(t, group.consumer, settled, "ack")
	due, err := group.frontier.ClaimDue(t.Context(), conditionalBase.Add(365*24*time.Hour), 10)
	if err != nil || len(due) != 0 {
		t.Fatalf("due after disabled observation = %+v, error = %v", due, err)
	}
}

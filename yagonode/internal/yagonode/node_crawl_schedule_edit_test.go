package yagonode

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/adminui"
	"github.com/D4rk4/yago/yagonode/internal/crawlschedule"
)

var errScheduledDispatchRefused = errors.New("scheduled dispatch refused")

type scriptedScheduleDispatch struct {
	starts  []adminui.CrawlStart
	err     error
	onStart func()
}

func (d *scriptedScheduleDispatch) Start(
	_ context.Context,
	start adminui.CrawlStart,
) (adminui.CrawlDispatch, error) {
	d.starts = append(d.starts, start)
	if d.onStart != nil {
		d.onStart()
	}

	return adminui.CrawlDispatch{}, d.err
}

func createDocsSchedule(t *testing.T, store *crawlschedule.Store) crawlschedule.Schedule {
	t.Helper()
	created, err := store.Create(context.Background(), crawlschedule.Schedule{
		Name: "Docs", Seeds: []string{"https://docs.example"},
		Scope: "domain", MaxDepth: 2, Interval: 24 * time.Hour,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	return created
}

func TestUpdateScheduleSavesSettingsAndRefusesBadInterval(t *testing.T) {
	store := scheduleFixture(t)
	source := newCrawlScheduleSource(store, &scriptedScheduleDispatch{})
	ctx := context.Background()
	created := createDocsSchedule(t, store)

	if err := source.UpdateSchedule(ctx, adminui.CrawlScheduleRequest{
		Name: "Docs", Seeds: []string{"https://docs.example"}, Interval: "soon",
	}); err == nil {
		t.Fatal("malformed interval must be refused")
	}
	if err := source.UpdateSchedule(ctx, adminui.CrawlScheduleRequest{
		Name: "Ghost", Seeds: []string{"https://docs.example"}, Interval: "24h",
	}); err == nil {
		t.Fatal("updating a missing schedule must be refused")
	}
	if err := source.UpdateSchedule(ctx, adminui.CrawlScheduleRequest{
		Name: "Docs", Seeds: []string{"https://blog.example"},
		Scope: "wide", MaxDepth: 4, Interval: "168h",
	}); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Seeds[0] != "https://blog.example" || got.Scope != "wide" || got.MaxDepth != 4 ||
		got.Interval != 168*time.Hour {
		t.Fatalf("updated = %+v", got)
	}
}

func TestRunScheduleDispatchesAndStampsLastRun(t *testing.T) {
	store := scheduleFixture(t)
	dispatch := &scriptedScheduleDispatch{}
	source := newCrawlScheduleSource(store, dispatch)
	ctx := context.Background()
	created := createDocsSchedule(t, store)
	if err := store.SetEnabled(ctx, created.ID, false); err != nil {
		t.Fatalf("pause: %v", err)
	}

	if err := source.RunSchedule(ctx, created.ID); err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(dispatch.starts) != 1 || dispatch.starts[0].Seeds[0] != "https://docs.example" ||
		dispatch.starts[0].MaxDepth != 2 {
		t.Fatalf("starts = %+v", dispatch.starts)
	}
	got, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.LastRun.IsZero() || got.Enabled {
		t.Fatalf("run must stamp the dispatch and keep the pause: %+v", got)
	}
}

func TestRunScheduleRefusalsLeaveLastRunUnchanged(t *testing.T) {
	store := scheduleFixture(t)
	dispatch := &scriptedScheduleDispatch{err: errScheduledDispatchRefused}
	source := newCrawlScheduleSource(store, dispatch)
	ctx := context.Background()
	created := createDocsSchedule(t, store)

	if err := source.RunSchedule(ctx, "ghost"); err == nil || len(dispatch.starts) != 0 {
		t.Fatalf("missing schedule = %v, starts %d", err, len(dispatch.starts))
	}
	if err := source.RunSchedule(ctx, created.ID); !errors.Is(err, errScheduledDispatchRefused) {
		t.Fatalf("refused dispatch = %v", err)
	}
	got, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if !got.LastRun.IsZero() {
		t.Fatalf("refused dispatch stamped %v", got.LastRun)
	}

	dispatch.err = nil
	dispatch.onStart = func() { _ = store.Delete(ctx, created.ID) }
	if err := source.RunSchedule(ctx, created.ID); err == nil {
		t.Fatal("a schedule deleted during dispatch must report the failed stamp")
	}
}

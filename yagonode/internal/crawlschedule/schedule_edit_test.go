package crawlschedule

import (
	"context"
	"reflect"
	"testing"
	"time"
)

func TestUpdateReplacesSettingsAndKeepsState(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	store := openStore(t, &now)
	ctx := context.Background()
	created, err := store.Create(ctx, validSchedule())
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := store.MarkRan(ctx, created.ID, now); err != nil {
		t.Fatalf("mark ran: %v", err)
	}
	if err := store.SetEnabled(ctx, created.ID, false); err != nil {
		t.Fatalf("pause: %v", err)
	}

	if err := store.Update(ctx, Schedule{
		Name:     "  Docs Site ",
		Seeds:    []string{" https://b.example ", ""},
		Scope:    "wide",
		MaxDepth: 4,
		Interval: 168 * time.Hour,
	}); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	want := Schedule{
		ID: created.ID, Name: created.Name, Seeds: []string{"https://b.example"},
		Scope: "wide", MaxDepth: 4, Interval: 168 * time.Hour, Enabled: false, LastRun: now,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("updated = %+v, want %+v", got, want)
	}
}

func TestUpdateRefusesInvalidOrMissingSchedule(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	store := openStore(t, &now)
	ctx := context.Background()
	created, err := store.Create(ctx, validSchedule())
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	refused := map[string]Schedule{
		"no seeds": {Name: created.Name, Seeds: []string{" "}, Interval: 2 * time.Hour},
		"tiny interval": {
			Name:     created.Name,
			Seeds:    []string{"https://b.example"},
			Interval: time.Minute,
		},
		"missing": {
			Name:     "Ghost",
			Seeds:    []string{"https://b.example"},
			Interval: 2 * time.Hour,
		},
	}
	for name, schedule := range refused {
		if err := store.Update(ctx, schedule); err == nil {
			t.Fatalf("%s must be refused", name)
		}
	}
	schedules, err := store.List(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(schedules) != 1 || !reflect.DeepEqual(schedules[0], created) {
		t.Fatalf("refused updates changed the store: %+v", schedules)
	}
}

func TestGetSurfacesMissingCorruptAndCancelledReads(t *testing.T) {
	store, engine := openCSStore(t)
	engine.seed(scheduleBucket, "corrupt", []byte("{bad"))
	if _, err := store.Get(context.Background(), "ghost"); err == nil {
		t.Fatal("a missing schedule must be an error")
	}
	if _, err := store.Get(context.Background(), "corrupt"); err == nil {
		t.Fatal("a corrupt schedule must be an error")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store.Get(ctx, "corrupt"); err == nil {
		t.Fatal("a cancelled read must be an error")
	}
}

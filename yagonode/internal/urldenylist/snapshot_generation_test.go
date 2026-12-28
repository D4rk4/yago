package urldenylist_test

import (
	"context"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/urldenylist"
)

func TestEachPublishedDenylistChangeStartsAGeneration(t *testing.T) {
	engine := newFakeEngine()
	store := fakeStore(t, engine)
	generation := store.Snapshot().Generation()
	changed := func(step string, want bool) {
		t.Helper()
		next := store.Snapshot().Generation()
		if (next > generation) != want {
			t.Fatalf("%s: generation %d after %d, want change = %t", step, next, generation, want)
		}
		generation = next
	}

	if err := store.Add(t.Context(), urldenylist.KindDomain, "blocked.example"); err != nil {
		t.Fatal(err)
	}
	changed("added rule", true)
	if err := store.Add(t.Context(), urldenylist.KindDomain, " "); err == nil {
		t.Fatal("empty rule accepted")
	}
	changed("refused rule", false)
	if _, err := store.Remove(t.Context(), urldenylist.KindDomain, "blocked.example"); err != nil {
		t.Fatal(err)
	}
	changed("removed rule", true)
	engine.updateErr = context.DeadlineExceeded
	if err := store.Add(t.Context(), urldenylist.KindDomain, "late.example"); err == nil {
		t.Fatal("partially committed rule succeeded")
	}
	changed("reconciled rule", true)
}

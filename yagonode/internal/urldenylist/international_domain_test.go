package urldenylist_test

import (
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/urldenylist"
)

func TestDomainRuleCoversBothSpellingsOfAnInternationalHost(t *testing.T) {
	for _, rule := range []string{"xn--bcher-kva.example", "bücher.example"} {
		store := openStore(t)
		if err := store.Add(t.Context(), urldenylist.KindDomain, rule); err != nil {
			t.Fatal(err)
		}
		snapshot := store.Snapshot()
		for rawURL, want := range map[string]bool{
			"https://bücher.example/a":             true,
			"https://BÜCHER.example./a":            true,
			"https://xn--bcher-kva.example/a":      true,
			"https://shop.bücher.example/a":        true,
			"https://shop.xn--bcher-kva.example/a": true,
			"https://bucher.example/a":             false,
			"https://other.example/a":              false,
			"https://notbücher.example/a":          false,
		} {
			if got := snapshot.Blocks(rawURL); got != want {
				t.Errorf("rule %q blocks %q = %t, want %t", rule, rawURL, got, want)
			}
		}
		if removed, err := store.Remove(
			t.Context(),
			urldenylist.KindDomain,
			rule,
		); err != nil ||
			!removed {
			t.Fatalf("remove %q = %t, %v", rule, removed, err)
		}
		if store.Snapshot().Blocks("https://bücher.example/a") {
			t.Errorf("removed rule %q still blocks", rule)
		}
	}
}

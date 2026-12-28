package crawldenylist_test

import (
	"testing"

	"github.com/D4rk4/yago/yago-crawler/internal/crawldenylist"
	"github.com/D4rk4/yago/yagocrawlcontract"
)

func TestDomainRuleBlocksBothSpellingsOfAnInternationalHost(t *testing.T) {
	for _, rule := range []string{"bücher.example", "xn--bcher-kva.example"} {
		t.Run(rule, func(t *testing.T) {
			policy, err := yagocrawlcontract.NewCrawlURLDenylist(nil, []string{rule})
			if err != nil {
				t.Fatal(err)
			}
			denylist := crawldenylist.New()
			if err := denylist.Apply(policy); err != nil {
				t.Fatal(err)
			}
			for target, blocked := range map[string]bool{
				"https://bücher.example/page":              true,
				"https://BÜCHER.example./page":             true,
				"https://shop.xn--bcher-kva.example/page":  true,
				"https://bucher.example/page":              false,
				"https://xn--bcher-kva.example.test/page":  false,
				"https://under_score.bücher.example/page":  true,
				"https://under_score.example/bücher/page/": false,
			} {
				if denylist.Blocks(target) != blocked {
					t.Errorf("Blocks(%q) = %t, want %t", target, !blocked, blocked)
				}
			}
		})
	}
}

func TestDomainRuleBlocksEachSpellingOfAnAddress(t *testing.T) {
	policy, err := yagocrawlcontract.NewCrawlURLDenylist(nil, []string{"2001:DB8:0:0:0:0:0:1"})
	if err != nil {
		t.Fatal(err)
	}
	denylist := crawldenylist.New()
	if err := denylist.Apply(policy); err != nil {
		t.Fatal(err)
	}
	for target, blocked := range map[string]bool{
		"https://[2001:db8::1]/page":            true,
		"https://[2001:db8:0:0:0:0:0:1]/page":   true,
		"https://[2001:db8::2]/page":            false,
		"https://2001-db8--1.example.test/page": false,
	} {
		if denylist.Blocks(target) != blocked {
			t.Errorf("Blocks(%q) = %t, want %t", target, !blocked, blocked)
		}
	}
}

func TestDomainRuleKeepsTheSpellingOfAnInvalidInternationalName(t *testing.T) {
	policy, err := yagocrawlcontract.NewCrawlURLDenylist(nil, []string{"xn--a.example"})
	if err != nil {
		t.Fatal(err)
	}
	denylist := crawldenylist.New()
	if err := denylist.Apply(policy); err != nil {
		t.Fatal(err)
	}
	for target, blocked := range map[string]bool{
		"https://xn--a.example/page":       true,
		"https://pages.XN--A.example/page": true,
		"https://a.example/page":           false,
	} {
		if denylist.Blocks(target) != blocked {
			t.Errorf("Blocks(%q) = %t, want %t", target, !blocked, blocked)
		}
	}
}

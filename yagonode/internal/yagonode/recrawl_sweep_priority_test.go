package yagonode

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/recrawlfrontier"
)

// seedDueAutomaticDiscoveryURL records a web-discovery seed profile exactly as the
// dispatch registry does for a published automatic-discovery order, then makes one
// of its URLs due for recrawl. legacyBudget reproduces a profile persisted before
// seeded orders carried an explicit whole-run cap: its handle omits that field, so
// old records keep resolving under the same handle after an upgrade.
func seedDueAutomaticDiscoveryURL(
	t *testing.T,
	frontier *recrawlfrontier.Frontier,
	url string,
	legacyBudget bool,
) yagocrawlcontract.CrawlProfile {
	t.Helper()
	template := yagocrawlcontract.CrawlProfile{
		Name:            webSeedProfileName,
		Scope:           yagocrawlcontract.ScopeDomain,
		URLMustMatch:    yagocrawlcontract.MatchAll,
		MaxDepth:        5,
		MaxPagesPerHost: 250,
		RecrawlIfOlder:  time.Hour,
	}
	if !legacyBudget {
		budget := 250
		template.MaxPagesPerRun = &budget
	}
	profile := yagocrawlcontract.NewCrawlProfile(template)
	ctx := context.Background()
	if err := frontier.RecordProfile(
		ctx,
		profile,
		yagocrawlcontract.CrawlOrderPriorityAutomaticDiscovery,
	); err != nil {
		t.Fatalf("record profile: %v", err)
	}
	if err := frontier.RecordFetch(ctx, url, profile.Handle, sweepBase); err != nil {
		t.Fatalf("record fetch: %v", err)
	}

	return profile
}

func sweepOneDueURL(
	t *testing.T,
	frontier *recrawlfrontier.Frontier,
) yagocrawlcontract.CrawlOrder {
	t.Helper()
	publisher := &capturingPublisher{}
	sweeper := recrawlSweeper{
		frontier:    frontier,
		conditional: conditionalRecrawl{frontier: frontier, documents: scriptedDocumentDirectory{}},
		publisher:   publisher,
		backlog:     publisher,
		initiator:   yagomodel.Hash("node"),
		mint:        func() []byte { return []byte("provenance") },
		now:         func() time.Time { return sweepBase.Add(2 * time.Hour) },
		batch:       8,
	}
	sweeper.sweepOnce(context.Background())
	orders := publisher.snapshot()
	if len(orders) != 1 {
		t.Fatalf("re-dispatched orders = %d, want 1", len(orders))
	}

	return orders[0]
}

func TestRecrawlSweepPreservesAutomaticDiscoveryPriority(t *testing.T) {
	frontier := openTestFrontier(t)
	seedDueAutomaticDiscoveryURL(t, frontier, "https://seed.example/page", false)

	order := sweepOneDueURL(t, frontier)

	if order.Priority != yagocrawlcontract.CrawlOrderPriorityAutomaticDiscovery {
		t.Fatalf("re-dispatched priority = %q, want automatic discovery", order.Priority)
	}
}

func TestRecrawlSweepBoundsLegacySeedProfileWholeRunBudget(t *testing.T) {
	frontier := openTestFrontier(t)
	profile := seedDueAutomaticDiscoveryURL(t, frontier, "https://seed.example/page", true)

	order := sweepOneDueURL(t, frontier)

	if !order.Recrawl {
		t.Fatal("due URL order is not marked for recrawl")
	}
	if budget := order.EffectiveMaxPagesPerRun(
		yagocrawlcontract.DefaultMaxPagesPerRun,
	); budget != 1 {
		t.Fatalf("re-dispatched whole-run budget = %d, want 1", budget)
	}
	if !reflect.DeepEqual(order.Profile, profile) {
		t.Fatalf("published profile changed: got %+v, want %+v", order.Profile, profile)
	}
	stored, priority, found, err := frontier.DispatchByHandle(t.Context(), profile.Handle)
	if err != nil || !found || priority != yagocrawlcontract.CrawlOrderPriorityAutomaticDiscovery ||
		!reflect.DeepEqual(stored, profile) {
		t.Fatalf(
			"stored profile changed: profile=%+v priority=%q found=%v err=%v",
			stored,
			priority,
			found,
			err,
		)
	}
}

func TestRecrawlSweepKeepsManualOrderPriority(t *testing.T) {
	frontier := openTestFrontier(t)
	profile := yagocrawlcontract.NewCrawlProfile(yagocrawlcontract.CrawlProfile{
		Name:            "Operator",
		Scope:           yagocrawlcontract.ScopeDomain,
		URLMustMatch:    yagocrawlcontract.MatchAll,
		MaxPagesPerHost: 250,
		RecrawlIfOlder:  time.Hour,
	})
	ctx := context.Background()
	if err := frontier.RecordProfile(
		ctx,
		profile,
		yagocrawlcontract.CrawlOrderPriorityNormal,
	); err != nil {
		t.Fatalf("record profile: %v", err)
	}
	if err := frontier.RecordFetch(
		ctx,
		"https://op.example/page",
		profile.Handle,
		sweepBase,
	); err != nil {
		t.Fatalf("record fetch: %v", err)
	}

	order := sweepOneDueURL(t, frontier)

	if order.Priority != yagocrawlcontract.CrawlOrderPriorityNormal {
		t.Fatalf("manual re-dispatch priority = %q, want normal", order.Priority)
	}
	if budget := order.EffectiveMaxPagesPerRun(
		yagocrawlcontract.DefaultMaxPagesPerRun,
	); budget != 1 {
		t.Fatalf("manual recrawl whole-run budget = %d, want 1", budget)
	}
}

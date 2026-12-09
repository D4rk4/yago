package frontier

import "github.com/D4rk4/yago/yagocrawlcontract"

func (seed CrawlRunSeed) effectiveMaxPagesPerRun(
	profile yagocrawlcontract.CrawlProfile,
	fallback int,
) int {
	order := yagocrawlcontract.CrawlOrder{
		Priority: seed.Priority,
		Profile:  profile,
		Requests: seed.RecrawlRequests,
		Recrawl:  seed.Recrawl,
	}

	return order.EffectiveMaxPagesPerRun(fallback)
}

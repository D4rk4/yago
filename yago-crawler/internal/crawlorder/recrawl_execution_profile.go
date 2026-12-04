package crawlorder

import "github.com/D4rk4/yago/yagocrawlcontract"

func recrawlExecutionProfile(order yagocrawlcontract.CrawlOrder) yagocrawlcontract.CrawlProfile {
	profile := order.Profile
	profile.MaxDepth = 0
	maximum := order.EffectiveMaxPagesPerRun(0)
	profile.MaxPagesPerRun = &maximum

	return profile
}

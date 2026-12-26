package crawlorder

import (
	"slices"

	"github.com/D4rk4/yago/yago-crawler/internal/crawladmission"
	"github.com/D4rk4/yago/yagocrawlcontract"
)

func admittedStartRequests(
	order yagocrawlcontract.CrawlOrder,
	profile crawladmission.AdmissionProfile,
	requests []yagocrawlcontract.CrawlRequest,
) []yagocrawlcontract.CrawlRequest {
	if order.Recrawl || order.Priority != yagocrawlcontract.CrawlOrderPriorityAutomaticDiscovery {
		return requests
	}

	return slices.DeleteFunc(requests, func(request yagocrawlcontract.CrawlRequest) bool {
		return len(profile.AdmitLinks(request.URL, []string{request.URL})) == 0
	})
}

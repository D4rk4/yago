package crawlorder

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/D4rk4/yago/yago-crawler/internal/boundedqueue"
	"github.com/D4rk4/yago/yago-crawler/internal/frontier"
	"github.com/D4rk4/yago/yagocrawlcontract"
)

func automaticDiscoveryOrder(urls ...string) yagocrawlcontract.CrawlOrder {
	profile := consumerProfile()
	order := yagocrawlcontract.CrawlOrder{
		Provenance: []byte("automatic discovery"),
		Priority:   yagocrawlcontract.CrawlOrderPriorityAutomaticDiscovery,
		Profile:    profile,
	}
	for _, url := range urls {
		order.Requests = append(order.Requests, yagocrawlcontract.CrawlRequest{
			URL: url, Mode: yagocrawlcontract.CrawlRequestModeURL, ProfileHandle: profile.Handle,
		})
	}

	return order
}

func TestAutomaticDiscoveryStartURLsObeyTheLinkRules(t *testing.T) {
	const (
		page     = "https://example.org/page"
		query    = "https://example.org/list?page=2"
		repeated = "https://example.org/a/a/a/a/a/"
	)
	recrawl := automaticDiscoveryOrder(page, query)
	recrawl.Recrawl = true
	operator := automaticDiscoveryOrder(page, query, repeated)
	operator.Priority = yagocrawlcontract.CrawlOrderPriorityNormal
	for name, search := range map[string]struct {
		order yagocrawlcontract.CrawlOrder
		want  []string
	}{
		"automatic discovery": {automaticDiscoveryOrder(page, query, repeated), []string{page}},
		"refresh":             {recrawl, []string{page, query}},
		"operator order":      {operator, []string{page, query, repeated}},
	} {
		t.Run(name, func(t *testing.T) {
			consumer := NewCrawlOrderConsumer(
				boundedqueue.NewBoundedQueue[CrawlOrderDelivery](1),
				frontier.NewFrontier(1, nil),
			)
			_, requests, prepared := consumer.prepareCrawlOrder(
				t.Context(), search.order, CrawlOrderDelivery{},
			)
			got := make([]string, 0, len(requests))
			for _, request := range requests {
				got = append(got, request.URL)
			}
			if !prepared || !slices.Equal(got, search.want) {
				t.Fatalf("prepared = %t, start URLs = %v, want %v", prepared, got, search.want)
			}
		})
	}
}

func TestAutomaticDiscoveryOrderWithoutAnAdmittedURLIsAcknowledged(t *testing.T) {
	settled := make(chan string, 1)
	settle := func(outcome string) func(context.Context) error {
		return func(context.Context) error {
			settled <- outcome

			return nil
		}
	}
	NewCrawlOrderConsumer(
		boundedqueue.NewBoundedQueue[CrawlOrderDelivery](1), frontier.NewFrontier(1, nil),
	).accept(t.Context(), CrawlOrderDelivery{
		Order: automaticDiscoveryOrder("https://example.org/list?page=2"),
		Ack:   settle("acknowledged"),
		Nak:   settle("returned"),
		Term:  settle("terminated"),
	})
	select {
	case outcome := <-settled:
		if outcome != "acknowledged" {
			t.Fatalf("order was %s", outcome)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("order was not settled")
	}
}

package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/D4rk4/yago/yago-crawler/internal/crawlorder"
	"github.com/D4rk4/yago/yago-crawler/internal/frontier"
	"github.com/D4rk4/yago/yago-crawler/internal/httpfetch"
	"github.com/D4rk4/yago/yago-crawler/internal/pageindex"
	"github.com/D4rk4/yago/yago-crawler/internal/pipeline"
	"github.com/D4rk4/yago/yagocrawlcontract/crawlrpc"
)

func TestRecrawlLaneClient(t *testing.T) {
	address := os.Getenv("YAGO_TEST_RECRAWL_LANE_ADDRESS")
	if address == "" {
		t.Skip("node fixture not requested")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	connection, err := grpc.NewClient(
		address,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = connection.Close() }()
	receiver := crawlorder.NewGRPCOrderReceiver(
		ctx,
		crawlrpc.NewCrawlExchangeClient(connection),
		"lane-worker",
		nil,
		crawlorder.WithWorkerLeaseSession("lane-session", nil),
	)
	var delivery crawlorder.CrawlOrderDelivery
	select {
	case delivery = <-receiver.Receive():
	case <-ctx.Done():
		t.Fatal("recrawl delivery timed out")
	}
	if !delivery.Order.Recrawl || len(delivery.Order.Requests) != 1 ||
		delivery.Order.Requests[0].URL != "https://example.test/due" {
		t.Fatalf("first delivery = %+v", delivery.Order)
	}
	requests := make(chan string, 1)
	transport := recrawlLaneTransport(requests)
	orders := make(observationOrders, 1)
	work := frontier.NewFrontier(4, nil)
	consumer := crawlorder.NewCrawlOrderConsumer(orders, work)
	worker := pipeline.NewPipeline(
		work,
		httpfetch.NewPageFetcher(&http.Client{Transport: transport}, "", 1<<20),
		pageindex.NewIndexBuilder(),
		&recrawlEmitter{},
	)
	acknowledged := make(chan error, 1)
	ack := delivery.Ack
	delivery.Ack = func(ctx context.Context) error {
		err := ack(ctx)
		acknowledged <- err
		return err
	}
	orders <- delivery
	consumerDone := make(chan struct{})
	workerDone := make(chan struct{})
	go func() { consumer.Run(ctx); close(consumerDone) }()
	go func() { worker.RunWorkers(ctx, ctx, 1); close(workerDone) }()
	select {
	case target := <-requests:
		if target != "https://example.test/due" {
			t.Fatalf("fetched URL = %q", target)
		}
	case <-ctx.Done():
		t.Fatal("recrawl fetch timed out")
	}
	select {
	case err := <-acknowledged:
		if err != nil {
			t.Fatalf("acknowledge recrawl: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("recrawl settlement timed out")
	}
	cancel()
	<-consumerDone
	<-workerDone
	consumer.WaitForSettlements()
}

func recrawlLaneTransport(requests chan<- string) http.RoundTripper {
	return crawlerRobotsRoundTrip(func(request *http.Request) (*http.Response, error) {
		requests <- request.URL.String()
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/html"}},
			Body:       io.NopCloser(strings.NewReader("<html><body>synthetic page</body></html>")),
			Request:    request,
		}, nil
	})
}

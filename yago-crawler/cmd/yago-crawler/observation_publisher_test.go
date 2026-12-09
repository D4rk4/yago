package main

import (
	"bytes"
	"context"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/D4rk4/yago/yago-crawler/internal/crawllease"
	"github.com/D4rk4/yago/yago-crawler/internal/crawlorder"
	"github.com/D4rk4/yago/yago-crawler/internal/frontier"
	"github.com/D4rk4/yago/yago-crawler/internal/ingest"
	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagocrawlcontract/crawlrpc"
)

type retryObservationSubmitter struct {
	payloads [][]byte
	leases   []string
	workers  []string
	sessions []string
}

func (submitter *retryObservationSubmitter) SubmitIngest(
	_ context.Context,
	message *crawlrpc.IngestBatchMessage,
	_ ...grpc.CallOption,
) (*crawlrpc.IngestAck, error) {
	submitter.payloads = append(submitter.payloads, bytes.Clone(message.GetBatchJson()))
	submitter.leases = append(submitter.leases, message.GetLeaseId())
	submitter.workers = append(submitter.workers, message.GetWorkerId())
	submitter.sessions = append(submitter.sessions, message.GetWorkerSessionId())
	if len(submitter.payloads) == 1 {
		return nil, status.Error(codes.Unavailable, "retry")
	}

	return &crawlrpc.IngestAck{}, nil
}

func TestPublisherRetriesClaimedObservationWithIdenticalBytes(t *testing.T) {
	profile := yagocrawlcontract.NewCrawlProfile(yagocrawlcontract.CrawlProfile{
		Scope: yagocrawlcontract.ScopeDomain, URLMustMatch: yagocrawlcontract.MatchAll,
		MaxPagesPerHost: yagocrawlcontract.UnlimitedPagesPerHost,
	})
	order := yagocrawlcontract.CrawlOrder{
		Provenance: []byte("publisher-retry"), Profile: profile,
		Requests: []yagocrawlcontract.CrawlRequest{{
			URL: "https://example.org/a", ProfileHandle: profile.Handle,
		}},
	}
	crawlFrontier := frontier.NewFrontier(1, nil)
	settled := startObservationOrder(t, crawlFrontier, order, nil)
	claimContext, stopClaim := context.WithTimeout(t.Context(), 2*time.Second)
	defer stopClaim()
	job, ok := crawlFrontier.Take(claimContext)
	if !ok || job.LeaseID != "lease" || job.ObservationID == "" || job.ObservedAt.IsZero() {
		t.Fatalf("claimed observation = %+v, returned = %t", job, ok)
	}
	batch := yagocrawlcontract.IngestBatch{
		SourceURL: job.URL, Provenance: job.Provenance, ProfileHandle: job.ProfileHandle,
		ObservationID: job.ObservationID, ObservedAt: job.ObservedAt,
		Document: yagocrawlcontract.DocumentIngest{
			NormalizedURL: job.URL, Title: "Synthetic page", FetchedAt: time.Now().UTC(),
		},
	}
	registry := crawllease.NewGrantRegistry(t.Context(), 1)
	if err := registry.Track("lease"); err != nil {
		t.Fatalf("track lease: %v", err)
	}
	registry.Renew(time.Now(), time.Hour, []string{"lease"}, []string{"lease"})
	submitter := &retryObservationSubmitter{}
	publisher := ingest.NewGRPCIngestPublisher(submitter,
		ingest.WithIngestLeaseSession("worker", "session", registry))
	if err := publisher.Publish(crawllease.WithLeaseID(t.Context(), "lease"), batch); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if len(submitter.payloads) != 2 || !bytes.Equal(submitter.payloads[0], submitter.payloads[1]) {
		t.Fatalf("retry payloads differ: %d attempts", len(submitter.payloads))
	}
	for attempt := range submitter.payloads {
		if submitter.leases[attempt] != "lease" || submitter.workers[attempt] != "worker" ||
			submitter.sessions[attempt] != "session" {
			t.Fatalf("attempt %d changed lease authorization", attempt)
		}
	}
	decoded, err := yagocrawlcontract.UnmarshalIngestBatch(submitter.payloads[0])
	if err != nil || decoded.ObservationID != job.ObservationID ||
		!decoded.ObservedAt.Equal(job.ObservedAt) || decoded.Document.Title != "Synthetic page" {
		t.Fatalf("serialized observation = %+v, %v", decoded, err)
	}
	if !registry.Confirmed("lease") {
		t.Fatal("retry revoked the lease")
	}
	crawlFrontier.Done(job, yagocrawlcontract.CrawlRunTally{})
	select {
	case disposition := <-settled:
		if disposition != "ack" {
			t.Fatalf("claimed run settlement = %s, want ack", disposition)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("claimed run did not settle")
	}
}

type observationOrders chan crawlorder.CrawlOrderDelivery

func (orders observationOrders) Receive() <-chan crawlorder.CrawlOrderDelivery {
	return orders
}

func startObservationOrder(
	t *testing.T,
	crawlFrontier *frontier.Frontier,
	order yagocrawlcontract.CrawlOrder,
	identity []byte,
) <-chan string {
	t.Helper()
	orders := make(observationOrders, 1)
	consumer := crawlorder.NewCrawlOrderConsumer(orders, crawlFrontier)
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	go func() {
		consumer.Run(ctx)
		close(stopped)
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
		consumer.WaitForSettlements()
	})
	settled := make(chan string, 1)
	orders <- crawlorder.CrawlOrderDelivery{
		LeaseID: "lease", Order: order, OrderIdentity: identity,
		Ack:  func(context.Context) error { settled <- "ack"; return nil },
		Nak:  func(context.Context) error { settled <- "nak"; return nil },
		Term: func(context.Context) error { settled <- "term"; return nil },
	}
	return settled
}

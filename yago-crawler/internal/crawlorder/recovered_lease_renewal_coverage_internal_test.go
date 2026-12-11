package crawlorder

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	grpc "google.golang.org/grpc"

	"github.com/D4rk4/yago/yago-crawler/internal/crawllease"
	"github.com/D4rk4/yago/yagocrawlcontract/crawlrpc"
)

type withheldRenewalHeartbeatClient struct {
	*fakeStreamer
	withheldLeaseID string
}

func (c *withheldRenewalHeartbeatClient) Heartbeat(
	_ context.Context,
	heartbeat *crawlrpc.WorkerHeartbeat,
	_ ...grpc.CallOption,
) (*crawlrpc.WorkerHeartbeatResult, error) {
	renewed := slices.DeleteFunc(
		slices.Clone(heartbeat.GetActiveLeaseIds()),
		func(leaseID string) bool { return leaseID == c.withheldLeaseID },
	)

	return &crawlrpc.WorkerHeartbeatResult{
		RenewedLeaseIds:      renewed,
		LeaseTtlMilliseconds: uint64(time.Minute / time.Millisecond),
	}, nil
}

func TestRecoveredLeaseExchangeRenewalRequirements(t *testing.T) {
	batch := []string{"settling", "fresh"}
	for _, test := range []struct {
		name            string
		withheldLeaseID string
		confirm         bool
		want            bool
	}{
		{name: "confirmation renewed in full", confirm: true, want: true},
		{name: "confirmation missing a settling lease", withheldLeaseID: "settling", confirm: true},
		{
			name:            "retention missing a settling lease",
			withheldLeaseID: "settling",
			want:            true,
		},
		{name: "retention missing a fresh lease", withheldLeaseID: "fresh"},
	} {
		t.Run(test.name, func(t *testing.T) {
			registry := crawllease.NewGrantRegistry(t.Context(), 2)
			confirmTestGrant(t, registry, "settling")
			if !registry.BeginSettlement("settling") {
				t.Fatal("settling grant did not begin settlement")
			}
			delivery := heartbeatDelivery{
				client: &withheldRenewalHeartbeatClient{
					fakeStreamer:    &fakeStreamer{ctx: t.Context()},
					withheldLeaseID: test.withheldLeaseID,
				},
				workerID:        "worker",
				workerSessionID: "session",
				leaseGrants:     registry,
				operation:       &sync.Mutex{},
			}
			exchange := delivery.retainRecoveredLeases
			if test.confirm {
				exchange = delivery.confirmRecoveredLeases
			}
			if got := exchange(t.Context(), batch); got != test.want {
				t.Fatalf("recovered lease exchange = %v, want %v", got, test.want)
			}
		})
	}
}

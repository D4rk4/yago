package crawlorder

import (
	"context"
	"log/slog"

	"github.com/D4rk4/yago/yagocrawlcontract/crawlrpc"
)

const msgRecoveredLeaseConfirmationIncomplete = "recovered crawl lease confirmation incomplete"

func nodeRenewedEveryLease(
	ctx context.Context,
	result *crawlrpc.WorkerHeartbeatResult,
	leaseIDs []string,
) bool {
	renewed := make(map[string]struct{}, len(result.GetRenewedLeaseIds()))
	for _, leaseID := range result.GetRenewedLeaseIds() {
		renewed[leaseID] = struct{}{}
	}
	missing := 0
	for _, leaseID := range leaseIDs {
		if _, found := renewed[leaseID]; !found {
			missing++
		}
	}
	if missing == 0 {
		return true
	}
	slog.WarnContext(
		ctx,
		msgRecoveredLeaseConfirmationIncomplete,
		slog.Int("leases", len(leaseIDs)),
		slog.Int("unrenewed", missing),
	)

	return false
}

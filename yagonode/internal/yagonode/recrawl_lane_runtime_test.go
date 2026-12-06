package yagonode

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
)

func TestRuntimeFetchesDueRecrawlAheadOfLegacyBacklog(t *testing.T) {
	var listener net.ListenConfig
	reserved, err := listener.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := reserved.Addr().String()
	if err := reserved.Close(); err != nil {
		t.Fatal(err)
	}
	storageVault := openTestVault(t)
	storage, err := openNodeStorage(t.Context(), storageVault, "")
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := buildCrawlRuntime(
		t.Context(),
		crawlConfig{ListenAddr: address},
		nodeIdentity(testConfig(t)),
		storage,
		storageVault,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(runtime.Close)
	profile := seedDueURL(t, runtime.frontier, "https://example.test/due")
	for index := range 24 {
		order := yagocrawlcontract.CrawlOrder{
			Profile: profile,
			Requests: []yagocrawlcontract.CrawlRequest{
				{URL: fmt.Sprintf("https://example.test/legacy-%d", index)},
			},
		}
		if index%2 != 0 {
			order.Priority = yagocrawlcontract.CrawlOrderPriorityAutomaticDiscovery
		}
		if err := runtime.broker.Orders.Publish(t.Context(), order); err != nil {
			t.Fatal(err)
		}
	}
	sweeper := runtime.recrawlSweeper()
	sweeper.now = func() time.Time { return sweepBase.Add(time.Hour) }
	sweeper.sweepOnce(t.Context())
	pending, err := runtime.broker.Orders.PendingRecrawls(t.Context())
	if err != nil || pending != 1 {
		t.Fatalf("pending recrawls = %d, %v", pending, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	command := exec.CommandContext(
		ctx,
		"go",
		"test",
		"./cmd/yago-crawler",
		"-run",
		"^TestRecrawlLaneClient$",
		"-count=1",
	)
	command.Dir = "../../../yago-crawler"
	command.Env = append(os.Environ(), "YAGO_TEST_RECRAWL_LANE_ADDRESS="+address)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("crawler fetch: %v\n%s", err, output)
	}
	depth, err := runtime.broker.Orders.Depth(t.Context())
	if err != nil || depth.Pending+depth.Leased != 24 {
		t.Fatalf("backlog depth = %+v, %v", depth, err)
	}
}

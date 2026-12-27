package searchremote

import (
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func TestVariantPassesCountPeerWithUnknownSupport(t *testing.T) {
	row := searchcore.Result{URL: "https://example.test/a", Source: searchcore.SourceRemote}
	fused := fuseRemoteVariantRankings([][]searchcore.Result{{row}, {row}})
	if len(fused) != 1 || fused[0].Score != 2*searchcore.ReciprocalRankContribution(1) {
		t.Fatalf("fused = %#v", fused)
	}
	if support, known := fused[0].Evidence.Value(
		searchcore.SignalPeerSupport,
	); !known ||
		support != 1 {
		t.Fatalf("peer support = %v/%t, want 1", support, known)
	}
}

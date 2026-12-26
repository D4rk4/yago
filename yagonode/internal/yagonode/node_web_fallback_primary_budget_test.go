package yagonode

import (
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/searchremote"
	"github.com/D4rk4/yago/yagonode/internal/snippetfetch"
)

func TestWebFallbackPrimaryStageLeavesWorkerHeadroom(t *testing.T) {
	stages := webFallbackPrimaryStageBudget + localExactRecoveryBudget
	workerBudget := interactiveSearchBudget - interactiveSearchCancellationGrace
	if headroom := workerBudget - stages; headroom < 150*time.Millisecond {
		t.Fatalf("primary stages = %s, headroom = %s", stages, headroom)
	}
}

func TestPrimaryStageHoldsTheSwarmSearchAndThePageProof(t *testing.T) {
	stages := searchremote.DefaultOverallTimeout + snippetfetch.EnrichmentBudget
	if stages > webFallbackPrimaryStageBudget {
		t.Fatalf("swarm and pages = %s, primary = %s", stages, webFallbackPrimaryStageBudget)
	}
}

func TestSwarmSearchHoldsTwoPeerRounds(t *testing.T) {
	rounds := 2 * searchremote.DefaultPerPeerTimeout
	if rounds > searchremote.DefaultOverallTimeout {
		t.Fatalf("two rounds = %s, swarm = %s", rounds, searchremote.DefaultOverallTimeout)
	}
}

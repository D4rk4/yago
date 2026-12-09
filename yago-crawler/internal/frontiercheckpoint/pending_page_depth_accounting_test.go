package frontiercheckpoint

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestPendingDepthPublicTotalBeforeEmptyBatch(t *testing.T) {
	const deep, admitted = 600, 300
	checkpoint, provenance, _ := depthScanFixture(t, 0, deep)
	pages := make([]Page, 0, admitted)
	for index := range admitted {
		pages = append(pages, testPage(
			fmt.Sprintf("https://example.com/admitted/%d", index),
			"example.com",
			fmt.Sprintf("admitted-%d", index),
			0,
		))
	}
	if got, err := checkpoint.Admit(testContext, provenance, pages); err != nil || got != admitted {
		t.Fatalf("admit shallow pages = %d, %v", got, err)
	}
	removed, err := checkpoint.DiscardPendingPagesBeyondDepth(testContext, provenance, 1)
	if err != nil || removed != deep {
		t.Fatalf("depth discard = %d, %v, want %d and nil", removed, err, deep)
	}
	snapshot, err := checkpoint.Load(testContext, provenance)
	if err != nil || snapshot.Counters.Pending != admitted ||
		snapshot.BudgetDiscardedPages != deep {
		t.Fatalf("depth discard snapshot = %+v, %v", snapshot, err)
	}
	if got, err := checkpoint.DiscardPendingPagesBeyondDepth(
		testContext,
		provenance,
		1,
	); err != nil ||
		got != 0 {
		t.Fatalf("repeat depth discard = %d, %v", got, err)
	}
}

func TestPendingDepthPublicPartialTotalOnCancellation(t *testing.T) {
	checkpoint, provenance, _ := depthScanFixture(t, 0, 600)
	ctx := &depthScanCancelContext{Context: context.Background()}
	removed, err := checkpoint.DiscardPendingPagesBeyondDepth(ctx, provenance, 1)
	if !errors.Is(err, context.Canceled) || removed != pendingPageBudgetBatchSize {
		t.Fatalf("canceled depth discard = %d, %v", removed, err)
	}
	snapshot, err := checkpoint.Load(testContext, provenance)
	if err != nil || snapshot.Counters.Pending != 344 ||
		snapshot.BudgetDiscardedPages != pendingPageBudgetBatchSize {
		t.Fatalf("canceled depth discard snapshot = %+v, %v", snapshot, err)
	}
}

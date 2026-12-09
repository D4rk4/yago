package frontiercheckpoint

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	bolt "go.etcd.io/bbolt"
)

func depthScanFixture(t *testing.T, admitted, deep int) (*FrontierCheckpoint, []byte, []Page) {
	t.Helper()
	checkpoint := openTestCheckpoint(t, testCheckpointPath(t))
	provenance := []byte("depth-scan")
	beginTestRun(t, checkpoint, provenance, []byte("depth-scan-order"))
	pages := make([]Page, 0, admitted+deep)
	for index := range admitted + deep {
		depth := 0
		if index >= admitted {
			depth = 2
		}
		pages = append(pages, testPage(
			fmt.Sprintf("https://example.com/page/%05d", index),
			"example.com",
			fmt.Sprintf("depth-scan-%05d", index),
			depth,
		))
	}
	if got, err := checkpoint.Admit(
		testContext,
		provenance,
		pages,
	); err != nil ||
		got != len(pages) {
		t.Fatalf("admit depth pages = %d, %v", got, err)
	}
	return checkpoint, provenance, pages
}

func runDepthScanBatch(
	t *testing.T,
	checkpoint *FrontierCheckpoint,
	discard *pendingPageDepthDiscard,
) pendingPageDepthScan {
	t.Helper()
	var scan pendingPageDepthScan
	if err := checkpoint.readTransaction(testContext, func(transaction *bolt.Tx) error {
		var scanErr error
		scan, scanErr = pendingPageURLsBeyondDepth(
			transaction.Bucket(pagesBucket),
			discard.prefix,
			discard.after,
			discard.maximumDepth,
		)
		return scanErr
	}); err != nil {
		t.Fatalf("inspect depth batch: %v", err)
	}
	if err := checkpoint.discardPendingPageDepthScan(testContext, discard); err != nil {
		t.Fatalf("discard depth batch: %v", err)
	}
	if !reflect.DeepEqual(discard.after, scan.after) || discard.complete != scan.complete ||
		discard.discarded != uint64(len(scan.pages)) {
		t.Fatalf("depth batch progress = %x/%v/%d, want %x/%v/%d", discard.after,
			discard.complete, discard.discarded, scan.after, scan.complete, len(scan.pages))
	}
	return scan
}

func TestPendingDepthScanIsLinearAndPreservesAllowedPages(t *testing.T) {
	const admitted, deep = 2000, 600
	checkpoint, provenance, pages := depthScanFixture(t, admitted, deep)
	prefix, err := provenancePrefix(provenance)
	if err != nil {
		t.Fatal(err)
	}
	discard := pendingPageDepthDiscard{provenance: provenance, prefix: prefix, maximumDepth: 1}
	var scanned int
	var removed uint64
	for {
		generation := recoveryCheckpointGeneration(t, checkpoint)
		scan := runDepthScanBatch(t, checkpoint, &discard)
		if got := recoveryCheckpointGeneration(t, checkpoint); discard.discarded > 0 &&
			got <= generation {
			t.Fatalf(
				"depth batch did not commit: generation %d, want greater than %d",
				got,
				generation,
			)
		}
		if scan.scanned > pendingPageBudgetBatchSize {
			t.Fatalf("depth batch scanned %d pages", scan.scanned)
		}
		scanned += scan.scanned
		if scanned > len(pages) {
			t.Fatalf("depth scan repeated pages: scanned %d, want at most %d", scanned, len(pages))
		}
		removed += discard.discarded
		if discard.complete {
			break
		}
	}
	if scanned != len(pages) || removed != deep {
		t.Fatalf(
			"depth scan scanned %d and discarded %d, want %d and %d",
			scanned,
			removed,
			len(pages),
			deep,
		)
	}
	snapshot, err := checkpoint.Load(testContext, provenance)
	if err != nil {
		t.Fatalf("load depth scan: %v", err)
	}
	if len(snapshot.Outstanding) != admitted || snapshot.Counters.Pending != admitted ||
		snapshot.BudgetDiscardedPages != deep {
		t.Fatalf(
			"depth scan totals = %d/%d/%d",
			len(snapshot.Outstanding),
			snapshot.Counters.Pending,
			snapshot.BudgetDiscardedPages,
		)
	}
	assertDepthScanPages(t, pages, snapshot.Outstanding)
}

func assertDepthScanPages(t *testing.T, pages, outstanding []Page) {
	t.Helper()
	index := 0
	for _, page := range pages {
		if page.Depth > 1 {
			continue
		}
		if index >= len(outstanding) || !reflect.DeepEqual(outstanding[index], page) {
			t.Fatalf("admitted page %d changed", index)
		}
		index++
	}
	if index != len(outstanding) {
		t.Fatalf("depth scan retained %d unexpected pages", len(outstanding)-index)
	}
}

func TestPendingDepthScanBoundsAdmittedBatchesWithoutCommits(t *testing.T) {
	checkpoint, provenance, pages := depthScanFixture(t, 700, 0)
	prefix, err := provenancePrefix(provenance)
	if err != nil {
		t.Fatal(err)
	}
	generation := recoveryCheckpointGeneration(t, checkpoint)
	discard := pendingPageDepthDiscard{provenance: provenance, prefix: prefix, maximumDepth: 1}
	scanned := 0
	batches := 0
	for {
		scan := runDepthScanBatch(t, checkpoint, &discard)
		batches++
		if scan.scanned > pendingPageBudgetBatchSize || discard.discarded != 0 {
			t.Fatalf("admitted depth batch = %+v, discarded %d", scan, discard.discarded)
		}
		scanned += scan.scanned
		if got := recoveryCheckpointGeneration(t, checkpoint); got != generation {
			t.Fatalf("admitted depth batch committed generation %d, want %d", got, generation)
		}
		if discard.complete {
			break
		}
	}
	if scanned != len(pages) || batches != 3 {
		t.Fatalf("admitted depth scan = %d pages in %d batches", scanned, batches)
	}
	if got, err := checkpoint.DiscardPendingPagesBeyondDepth(
		testContext,
		provenance,
		1,
	); err != nil ||
		got != 0 {
		t.Fatalf("repeat admitted depth scan = %d, %v", got, err)
	}
	if got := recoveryCheckpointGeneration(t, checkpoint); got != generation {
		t.Fatalf("repeat admitted depth scan committed generation %d, want %d", got, generation)
	}
}

func TestPendingDepthScanContinuesAfterConcurrentChanges(t *testing.T) {
	checkpoint, provenance, pages := depthScanFixture(t, 300, 1)
	prefix, err := provenancePrefix(provenance)
	if err != nil {
		t.Fatal(err)
	}
	discard := pendingPageDepthDiscard{provenance: provenance, prefix: prefix, maximumDepth: 1}
	first := runDepthScanBatch(t, checkpoint, &discard)
	if first.scanned != pendingPageBudgetBatchSize || discard.complete {
		t.Fatalf("first depth scan = %+v", first)
	}
	if err := checkpoint.CompletePage(
		testContext,
		provenance,
		pages[pendingPageBudgetBatchSize-1].URL,
		PageCompletion{},
	); err != nil {
		t.Fatalf("remove cursor page: %v", err)
	}
	added := testPage("https://example.com/added", "example.com", "depth-scan-added", 2)
	if admitted, err := checkpoint.Admit(
		testContext,
		provenance,
		[]Page{added},
	); err != nil ||
		admitted != 1 {
		t.Fatalf("admit page between scans = %d, %v", admitted, err)
	}
	second := runDepthScanBatch(t, checkpoint, &discard)
	if !discard.complete || discard.discarded != 2 || second.scanned != 46 {
		t.Fatalf("depth scan after changes = %+v, discarded %d", second, discard.discarded)
	}
	snapshot, err := checkpoint.Load(testContext, provenance)
	if err != nil || len(snapshot.Outstanding) != 299 {
		t.Fatalf("depth scan after changes snapshot = %+v, %v", snapshot, err)
	}
	remaining := append([]Page(nil), pages[:pendingPageBudgetBatchSize-1]...)
	remaining = append(remaining, pages[pendingPageBudgetBatchSize:300]...)
	if !reflect.DeepEqual(snapshot.Outstanding, remaining) {
		t.Fatal("depth scan retained an incorrect page after concurrent changes")
	}
}

type depthScanCancelContext struct {
	context.Context
	checks int
}

func (ctx *depthScanCancelContext) Err() error {
	ctx.checks++
	if ctx.checks > 1 {
		return context.Canceled
	}
	return nil
}

func TestPendingDepthScanStopsBetweenBatchesOnCancellation(t *testing.T) {
	checkpoint, provenance, _ := depthScanFixture(t, 300, 1)
	ctx := &depthScanCancelContext{Context: context.Background()}
	generation := recoveryCheckpointGeneration(t, checkpoint)
	discarded, err := checkpoint.DiscardPendingPagesBeyondDepth(ctx, provenance, 1)
	if !errors.Is(err, context.Canceled) || discarded != 0 || ctx.checks != 2 {
		t.Fatalf("canceled depth scan = %d, %v, checks %d", discarded, err, ctx.checks)
	}
	if got := recoveryCheckpointGeneration(t, checkpoint); got != generation {
		t.Fatalf("canceled admitted batch committed generation %d, want %d", got, generation)
	}
}

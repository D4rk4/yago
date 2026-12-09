package frontiercheckpoint

import (
	"context"
	"testing"
)

func TestRetiredHostRecoveryDropsAllRetiredHostsInOnePass(t *testing.T) {
	checkpoint := openTestCheckpoint(t, testCheckpointPath(t))
	provenance := []byte("single-pass-retirement")
	retiredHosts := []string{
		"first-retired.example",
		"second-retired.example",
		"third-retired.example",
	}
	pagesPerHost := 200
	hostPages := make([][]Page, 0, len(retiredHosts)+1)
	for _, host := range append(append([]string(nil), retiredHosts...), "kept.example") {
		hostPages = append(hostPages, checkpointTransitionTestPages(host, pagesPerHost))
	}
	pages := make([]Page, 0, pagesPerHost*len(hostPages))
	for index := range pagesPerHost {
		for _, owned := range hostPages {
			pages = append(pages, owned[index])
		}
	}
	beginTestRun(t, checkpoint, provenance, []byte("single-pass-retirement-order"))
	admitCheckpointTestPages(t, checkpoint, provenance, pages)
	prefix, _ := provenancePrefix(provenance)
	for _, host := range retiredHosts {
		retireCheckpointTestHost(t, checkpoint, provenance, host)
	}
	generation := recoveryCheckpointGeneration(t, checkpoint)
	if err := checkpoint.resumeRetiredHostTransitions(testContext); err != nil {
		t.Fatalf("resume single-pass retirement: %v", err)
	}
	chunks := (len(pages) + retirementPagesPerTransaction - 1) / retirementPagesPerTransaction
	if got := recoveryCheckpointGeneration(t, checkpoint); got != generation+chunks {
		t.Fatalf("single-pass retirement commits = %d, want %d", got-generation, chunks)
	}
	snapshot, err := checkpoint.Load(testContext, provenance)
	if err != nil || snapshot.Counters.Pending != uint64(pagesPerHost) ||
		len(snapshot.Outstanding) != pagesPerHost {
		t.Fatalf("single-pass retirement snapshot = %+v, %v", snapshot, err)
	}
	for _, page := range snapshot.Outstanding {
		if page.Host != "kept.example" {
			t.Fatalf("retired host page survived single pass: %+v", page)
		}
	}
	for _, host := range retiredHosts {
		record := loadTestHostRecord(t, checkpoint, prefix, host)
		if !record.RetirementScanned || record.RetirementCursor != uint64(len(pages)) {
			t.Fatalf("single-pass retirement record %s = %+v", host, record)
		}
	}
	if kept := loadTestHostRecord(t, checkpoint, prefix, "kept.example"); kept.Retired ||
		kept.RetirementScanned {
		t.Fatalf("kept host record = %+v", kept)
	}
}

func TestRetiredHostRecoveryCommitsOnlyChangedChunks(t *testing.T) {
	checkpoint := openTestCheckpoint(t, testCheckpointPath(t))
	provenance := []byte("unchanged-retirement-chunks")
	retired := checkpointTransitionTestPages("early-retired.example", 1)
	kept := checkpointTransitionTestPages("late-kept.example", retirementPagesPerTransaction*2+88)
	pages := append(append([]Page(nil), retired...), kept...)
	beginTestRun(t, checkpoint, provenance, []byte("unchanged-retirement-chunks-order"))
	admitCheckpointTestPages(t, checkpoint, provenance, pages)
	prefix, _ := provenancePrefix(provenance)
	retireCheckpointTestHost(t, checkpoint, provenance, "early-retired.example")
	generation := recoveryCheckpointGeneration(t, checkpoint)
	if err := checkpoint.resumeRetiredHostTransitions(testContext); err != nil {
		t.Fatalf("resume early retirement: %v", err)
	}
	if got := recoveryCheckpointGeneration(t, checkpoint); got != generation+2 {
		t.Fatalf("early retirement commits = %d, want 2", got-generation)
	}
	record := loadTestHostRecord(t, checkpoint, prefix, "early-retired.example")
	if !record.RetirementScanned || record.RetirementCursor != uint64(len(pages)) {
		t.Fatalf("early retirement record = %+v", record)
	}
	snapshot, err := checkpoint.Load(testContext, provenance)
	if err != nil || snapshot.Counters.Pending != uint64(len(kept)) {
		t.Fatalf("early retirement snapshot = %+v, %v", snapshot, err)
	}
	settled := recoveryCheckpointGeneration(t, checkpoint)
	pass := retiredHostTestPass(provenance, prefix, "early-retired.example")
	if err := checkpoint.resumeRetiredHostPassChunk(testContext, pass); err != nil || !pass.done {
		t.Fatalf("scanned retirement pass = done %t, %v", pass.done, err)
	}
	if err := checkpoint.resumeRetiredHostTransitions(testContext); err != nil {
		t.Fatalf("resume settled retirement: %v", err)
	}
	if got := recoveryCheckpointGeneration(t, checkpoint); got != settled {
		t.Fatalf("settled retirement commits = %d, want 0", got-settled)
	}
}

func TestRetiredHostRecoveryResumesFromEarliestHostCursor(t *testing.T) {
	checkpoint := openTestCheckpoint(t, testCheckpointPath(t))
	provenance := []byte("earliest-cursor-retirement")
	first := checkpointTransitionTestPages("first-cursor.example", retirementPagesPerTransaction)
	second := checkpointTransitionTestPages("second-cursor.example", retirementPagesPerTransaction)
	pages := make([]Page, 0, len(first)+len(second))
	for index := range first {
		pages = append(pages, first[index], second[index])
	}
	beginTestRun(t, checkpoint, provenance, []byte("earliest-cursor-retirement-order"))
	admitCheckpointTestPages(t, checkpoint, provenance, pages)
	if err := checkpoint.FinishSeeding(testContext, provenance, testRunTally()); err != nil {
		t.Fatalf("finish earliest cursor seeding: %v", err)
	}
	prefix, _ := provenancePrefix(provenance)
	retireCheckpointTestHost(t, checkpoint, provenance, "first-cursor.example")
	pass := retiredHostTestPass(provenance, prefix, "first-cursor.example")
	if err := checkpoint.resumeRetiredHostPassChunk(testContext, pass); err != nil || pass.done {
		t.Fatalf("first partial retirement pass = done %t, %v", pass.done, err)
	}
	record := loadTestHostRecord(t, checkpoint, prefix, "first-cursor.example")
	if record.RetirementCursor != retirementPagesPerTransaction || record.RetirementScanned {
		t.Fatalf("first partial retirement record = %+v", record)
	}
	retireCheckpointTestHost(t, checkpoint, provenance, "second-cursor.example")
	if err := checkpoint.resumeRetiredHostTransitions(testContext); err != nil {
		t.Fatalf("resume earliest cursor retirement: %v", err)
	}
	state, err := checkpoint.Inspect(
		testContext,
		provenance,
		[]byte("earliest-cursor-retirement-order"),
	)
	if err != nil || state.Status != RunCompleted || state.Pending != 0 {
		t.Fatalf("earliest cursor retirement state = %+v, %v", state, err)
	}
}

func resumeRetiredHostTestChunk(
	ctx context.Context,
	checkpoint *FrontierCheckpoint,
	provenance []byte,
	prefix []byte,
	host string,
) (bool, error) {
	pass := retiredHostTestPass(provenance, prefix, host)
	err := checkpoint.resumeRetiredHostPassChunk(ctx, pass)

	return pass.done, err
}

func retiredHostTestPass(provenance []byte, prefix []byte, hosts ...string) *retiredHostPass {
	return &retiredHostPass{transition: retiredHostTransition{
		provenance: provenance,
		prefix:     prefix,
		hosts:      hosts,
	}}
}

package redirectpurge

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"testing"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

type fakeCorpus struct {
	docs   []documentstore.Document
	reads  []string
	limits []int
}

func (f *fakeCorpus) ReadStoredDocumentBatch(
	ctx context.Context,
	continuation string,
	limit int,
) (documentstore.StoredDocumentBatch, error) {
	f.reads = append(f.reads, continuation)
	f.limits = append(f.limits, limit)
	if err := ctx.Err(); err != nil {
		return documentstore.StoredDocumentBatch{}, fmt.Errorf("read batch: %w", err)
	}
	start := 0
	if continuation != "" {
		parsed, err := strconv.Atoi(continuation)
		if err != nil {
			return documentstore.StoredDocumentBatch{}, fmt.Errorf("parse position: %w", err)
		}
		start = parsed
	}
	end := min(start+limit, len(f.docs))
	batch := documentstore.StoredDocumentBatch{Documents: f.docs[start:end], Examined: end - start}
	if end == len(f.docs) {
		batch.Complete = true
	} else {
		batch.Continuation = strconv.Itoa(end)
	}

	return batch, nil
}

type fakeCheckpoints struct {
	stored   SweepCheckpoint
	found    bool
	loadErr  error
	writeErr error
	writes   []SweepCheckpoint
}

func (f *fakeCheckpoints) Load(context.Context) (SweepCheckpoint, bool, error) {
	return f.stored, f.found, f.loadErr
}

func (f *fakeCheckpoints) Replace(_ context.Context, checkpoint SweepCheckpoint) error {
	f.writes = append(f.writes, checkpoint)
	if f.writeErr != nil {
		return f.writeErr
	}
	f.stored, f.found = checkpoint, true

	return nil
}

func (f *fakeCheckpoints) recordedCompletion() bool {
	for _, checkpoint := range f.writes {
		if checkpoint.Complete {
			return true
		}
	}

	return false
}

type fakeLineagePurger struct {
	purged []string
	hashes []yagomodel.Hash
	fail   map[string]bool
}

func (f *fakeLineagePurger) PurgeResolved(
	_ context.Context,
	urls []string,
	hashes []yagomodel.Hash,
) error {
	if len(urls) == 0 {
		return nil
	}
	if f.fail[urls[0]] {
		return errors.New("lineage busy")
	}
	f.purged = append(f.purged, urls...)
	f.hashes = append(f.hashes, hashes...)

	return nil
}

func corpusOf(urls ...string) *fakeCorpus {
	corpus := &fakeCorpus{}
	for _, documentURL := range urls {
		corpus.docs = append(corpus.docs, documentstore.Document{NormalizedURL: documentURL})
	}

	return corpus
}

// TestSweepRemovesTrackingRedirects pins SEARCH-29: bing /ck/ documents leave
// both the index and the vault, real destinations stay, and a document whose
// canonical URL is the redirect is condemned even with a clean normalized URL.
func TestSweepRemovesTrackingRedirects(t *testing.T) {
	corpus := &fakeCorpus{docs: []documentstore.Document{
		{NormalizedURL: "https://www.bing.com/ck/a?u=a1aHR0cHM6Ly9leGFtcGxlLm9yZw"},
		{NormalizedURL: "https://example.org/page"},
		{NormalizedURL: "https://kept.example/x", CanonicalURL: "https://bing.com/ck/a?u=a1x"},
		{NormalizedURL: "https://bingo.combo.example/ck/a"},
	}}
	purger := &fakeLineagePurger{}
	checkpoints := &fakeCheckpoints{}

	New(corpus, checkpoints, purger.PurgeResolved).Run(context.Background())

	want := []string{
		"https://www.bing.com/ck/a?u=a1aHR0cHM6Ly9leGFtcGxlLm9yZw",
		"https://kept.example/x",
	}
	if len(purger.purged) != 2 || purger.purged[0] != want[0] ||
		purger.purged[1] != want[1] || len(purger.hashes) != 2 {
		t.Fatalf("lineage purges = %v / %v", purger.purged, purger.hashes)
	}
	if checkpoints.stored != (SweepCheckpoint{RuleVersion: PurgeRuleVersion, Complete: true}) {
		t.Fatalf("completed pass checkpoint = %+v", checkpoints.stored)
	}
}

func TestSweepSurvivesPerDocumentFailures(t *testing.T) {
	first := "https://bing.com/ck/a?u=a1one"
	second := "https://bing.com/ck/b?u=a1two"
	purger := &fakeLineagePurger{fail: map[string]bool{first: true}}
	checkpoints := &fakeCheckpoints{}

	New(corpusOf(first, second), checkpoints, purger.PurgeResolved).Run(context.Background())

	if len(purger.purged) != 1 || purger.purged[0] != second {
		t.Fatalf("failed lineage purge must not stop the pass: %v", purger.purged)
	}
	if len(checkpoints.writes) != 0 {
		t.Fatalf("a pass with a failed purge recorded %+v", checkpoints.writes)
	}
}

func TestSweepSkipsUnhashableRedirect(t *testing.T) {
	purger := &fakeLineagePurger{}
	checkpoints := &fakeCheckpoints{}
	sweeper := New(corpusOf("https://bing.com/ck/a?u=a1one"), checkpoints, purger.PurgeResolved)
	sweeper.hashURL = func(string) (yagomodel.URLHash, error) {
		return "", errors.New("hash failed")
	}
	sweeper.Run(t.Context())
	if len(purger.purged) != 0 {
		t.Fatalf("unhashable redirect purge = %v", purger.purged)
	}
	if !checkpoints.recordedCompletion() {
		t.Fatal("a permanently unhashable redirect blocked pass completion")
	}
}

func TestSweepCancelledBeforeScanChangesNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	purger := &fakeLineagePurger{}
	checkpoints := &fakeCheckpoints{}

	New(corpusOf("https://bing.com/ck/a?u=a1one"), checkpoints, purger.PurgeResolved).Run(ctx)

	if len(purger.purged) != 0 || len(checkpoints.writes) != 0 {
		t.Fatalf("a cancelled scan changed state: %v / %+v", purger.purged, checkpoints.writes)
	}
}

type cancellingLineagePurger struct {
	cancel context.CancelFunc
	purged []string
}

func (c *cancellingLineagePurger) PurgeResolved(
	_ context.Context,
	urls []string,
	_ []yagomodel.Hash,
) error {
	c.cancel()
	c.purged = append(c.purged, urls...)

	return nil
}

// TestSweepAbortsDeletesOnCancel pins the shutdown contract behind
// SERVE-LIFECYCLE-01: once the context is cancelled, Run returns between
// documents instead of finishing the delete pass, so a shutdown joining the
// sweep is never held for the remaining corpus.
func TestSweepAbortsDeletesOnCancel(t *testing.T) {
	for _, urls := range [][]string{
		{"https://bing.com/ck/a?u=a1one", "https://bing.com/ck/a?u=a1two"},
		{"https://bing.com/ck/a?u=a1one"},
	} {
		ctx, cancel := context.WithCancel(context.Background())
		purger := &cancellingLineagePurger{cancel: cancel}
		checkpoints := &fakeCheckpoints{}

		New(corpusOf(urls...), checkpoints, purger.PurgeResolved).Run(ctx)

		if len(purger.purged) != 1 || len(checkpoints.writes) != 0 {
			t.Fatalf("cancelled pass = %v / %+v", purger.purged, checkpoints.writes)
		}
	}
}

func TestSweepSkipsAfterCompletePassOfCurrentRule(t *testing.T) {
	target := "https://bing.com/ck/a?u=a1one"
	current := corpusOf(target)
	purger := &fakeLineagePurger{}
	New(current, &fakeCheckpoints{
		stored: SweepCheckpoint{RuleVersion: PurgeRuleVersion, Complete: true},
		found:  true,
	}, purger.PurgeResolved).Run(t.Context())
	if len(current.reads) != 0 || len(purger.purged) != 0 {
		t.Fatalf("completed rule rescanned: %v / %v", current.reads, purger.purged)
	}

	older := corpusOf(target)
	checkpoints := &fakeCheckpoints{
		stored: SweepCheckpoint{
			RuleVersion:  PurgeRuleVersion - 1,
			Continuation: "1",
			Complete:     true,
		},
		found: true,
	}
	New(older, checkpoints, purger.PurgeResolved).Run(t.Context())
	if len(older.reads) != 1 || older.reads[0] != "" || len(purger.purged) != 1 {
		t.Fatalf("older rule did not restart the pass: %v / %v", older.reads, purger.purged)
	}
	if checkpoints.stored != (SweepCheckpoint{RuleVersion: PurgeRuleVersion, Complete: true}) {
		t.Fatalf("restarted pass checkpoint = %+v", checkpoints.stored)
	}
}

func TestSweepResumesFromStoredContinuation(t *testing.T) {
	first := "https://bing.com/ck/a?u=a1one"
	second := "https://bing.com/ck/a?u=a1two"
	corpus := corpusOf(first, second)
	purger := &fakeLineagePurger{}

	New(corpus, &fakeCheckpoints{
		stored: SweepCheckpoint{RuleVersion: PurgeRuleVersion, Continuation: "1"},
		found:  true,
	}, purger.PurgeResolved).Run(t.Context())

	if len(corpus.reads) != 1 || corpus.reads[0] != "1" ||
		len(purger.purged) != 1 || purger.purged[0] != second {
		t.Fatalf("resumed pass = %v / %v", corpus.reads, purger.purged)
	}
}

func TestSweepRecordsProgressInBoundedBatches(t *testing.T) {
	urls := make([]string, sweepBatchSize*sweepCheckpointBatchInterval+1)
	for index := range urls {
		urls[index] = "https://example.org/page-" + strconv.Itoa(index)
	}
	corpus := corpusOf(urls...)
	checkpoints := &fakeCheckpoints{}
	purger := &fakeLineagePurger{}

	New(corpus, checkpoints, purger.PurgeResolved).Run(t.Context())

	if len(corpus.reads) != sweepCheckpointBatchInterval+1 {
		t.Fatalf("batch reads = %d", len(corpus.reads))
	}
	for _, limit := range corpus.limits {
		if limit != sweepBatchSize {
			t.Fatalf("batch limit = %d, want %d", limit, sweepBatchSize)
		}
	}
	progress := SweepCheckpoint{
		RuleVersion:  PurgeRuleVersion,
		Continuation: strconv.Itoa(sweepBatchSize * sweepCheckpointBatchInterval),
	}
	if len(checkpoints.writes) != 2 || checkpoints.writes[0] != progress ||
		!checkpoints.writes[1].Complete {
		t.Fatalf("checkpoint writes = %+v", checkpoints.writes)
	}

	urls[0] = "https://bing.com/ck/a?u=a1one"
	failing := &fakeLineagePurger{fail: map[string]bool{urls[0]: true}}
	held := &fakeCheckpoints{}
	New(corpusOf(urls...), held, failing.PurgeResolved).Run(t.Context())
	if len(held.writes) != 0 {
		t.Fatalf("progress moved past a failed purge: %+v", held.writes)
	}
}

func TestSweepRestartsAfterRejectedContinuation(t *testing.T) {
	target := "https://bing.com/ck/a?u=a1one"
	checkpoints := &fakeCheckpoints{
		stored: SweepCheckpoint{RuleVersion: PurgeRuleVersion, Continuation: "rejected"},
		found:  true,
	}
	purger := &fakeLineagePurger{}
	sweeper := New(corpusOf(target), checkpoints, purger.PurgeResolved)

	sweeper.Run(t.Context())
	if checkpoints.stored != (SweepCheckpoint{RuleVersion: PurgeRuleVersion}) ||
		len(purger.purged) != 0 {
		t.Fatalf("rejected continuation = %+v / %v", checkpoints.stored, purger.purged)
	}

	sweeper.Run(t.Context())
	if len(purger.purged) != 1 || !checkpoints.stored.Complete {
		t.Fatalf("fresh pass after reset = %v / %+v", purger.purged, checkpoints.stored)
	}
}

func TestSweepContinuesWhenCheckpointWriteFails(t *testing.T) {
	target := "https://bing.com/ck/a?u=a1one"
	purger := &fakeLineagePurger{}
	checkpoints := &fakeCheckpoints{writeErr: errors.New("write refused")}

	New(corpusOf(target), checkpoints, purger.PurgeResolved).Run(t.Context())

	if len(purger.purged) != 1 || len(checkpoints.writes) != 1 || checkpoints.found {
		t.Fatalf("refused checkpoint write = %v / %+v", purger.purged, checkpoints.writes)
	}
}

func TestSweepSkipsWhenCheckpointLoadFails(t *testing.T) {
	corpus := corpusOf("https://bing.com/ck/a?u=a1one")
	purger := &fakeLineagePurger{}

	New(corpus, &fakeCheckpoints{loadErr: errors.New("read refused")}, purger.PurgeResolved).
		Run(t.Context())

	if len(corpus.reads) != 0 || len(purger.purged) != 0 {
		t.Fatalf("unreadable checkpoint scanned: %v / %v", corpus.reads, purger.purged)
	}
}

func TestNewDisablesOnMissingDependencies(t *testing.T) {
	purger := &fakeLineagePurger{}
	if New(nil, &fakeCheckpoints{}, purger.PurgeResolved) != nil ||
		New(&fakeCorpus{}, nil, purger.PurgeResolved) != nil ||
		New(&fakeCorpus{}, &fakeCheckpoints{}, nil) != nil {
		t.Fatal("missing dependency must disable the sweeper")
	}
	if New(&fakeCorpus{}, &fakeCheckpoints{}, purger.PurgeResolved) == nil {
		t.Fatal("complete dependencies must enable the sweeper")
	}
	var disabled *Sweeper
	disabled.Run(context.Background())
}

func TestIsTrackingRedirect(t *testing.T) {
	cases := map[string]bool{
		"https://www.bing.com/ck/a?u=a1x": true,
		"https://bing.com/ck/a":           true,
		"https://cn.bing.com/ck/a?u=a1y":  true,
		"https://bing.com/search?q=x":     false,
		"https://notbing.com/ck/a":        false,
		"https://example.org/":            false,
		"":                                false,
		"://bad":                          false,
	}
	for rawURL, want := range cases {
		if got := IsTrackingRedirect(rawURL); got != want {
			t.Fatalf("IsTrackingRedirect(%q) = %v, want %v", rawURL, got, want)
		}
	}
}

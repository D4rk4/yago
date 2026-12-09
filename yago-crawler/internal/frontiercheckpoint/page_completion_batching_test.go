package frontiercheckpoint

import (
	"fmt"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
)

func beginCompletionBatchRun(
	t *testing.T,
	checkpoint *FrontierCheckpoint,
	provenance []byte,
	pageCount int,
) []Page {
	t.Helper()
	beginTestRun(t, checkpoint, provenance, []byte("completion-batch-identity"))
	pages := make([]Page, 0, pageCount)
	for index := range pageCount {
		pages = append(pages, testPage(
			fmt.Sprintf("https://example.com/page-%02d", index),
			"example.com",
			fmt.Sprintf("observation-%02d", index),
			index,
		))
	}
	if admitted, err := checkpoint.Admit(testContext, provenance, pages); err != nil ||
		admitted != pageCount {
		t.Fatalf("admit pages = %d, %v", admitted, err)
	}
	if err := checkpoint.FinishSeeding(
		testContext,
		provenance,
		yagocrawlcontract.CrawlRunTally{},
	); err != nil {
		t.Fatalf("finish seeding: %v", err)
	}

	return pages
}

func completePagesConcurrently(
	checkpoint *FrontierCheckpoint,
	provenance []byte,
	completions map[string]PageCompletion,
) map[string]error {
	var writers sync.WaitGroup
	var recording sync.Mutex
	errorsByPage := make(map[string]error, len(completions))
	start := make(chan struct{})
	for pageURL, completion := range completions {
		writers.Add(1)
		go func() {
			defer writers.Done()
			<-start
			err := checkpoint.CompletePage(testContext, provenance, pageURL, completion)
			recording.Lock()
			errorsByPage[pageURL] = err
			recording.Unlock()
		}()
	}
	close(start)
	writers.Wait()

	return errorsByPage
}

func TestConcurrentPageCompletionsOfOneRunShareOneTransaction(t *testing.T) {
	checkpoint := openTestCheckpoint(t, testCheckpointPath(t))
	const completions = 16
	provenance := []byte("completion-batch-run")
	pages := beginCompletionBatchRun(t, checkpoint, provenance, completions)
	checkpoint.database.MaxBatchDelay = time.Second
	checkpoint.database.MaxBatchSize = completions
	requests := make(map[string]PageCompletion, completions)
	for _, page := range pages {
		requests[page.URL] = PageCompletion{Tally: yagocrawlcontract.CrawlRunTally{Fetched: 1}}
	}
	before := currentTransactionID(t, checkpoint)
	for pageURL, err := range completePagesConcurrently(checkpoint, provenance, requests) {
		if err != nil {
			t.Fatalf("complete %s: %v", pageURL, err)
		}
	}
	if delta := currentTransactionID(t, checkpoint) - before; delta != 1 {
		t.Fatalf("durable commits for %d completions = %d, want 1", completions, delta)
	}
	snapshot, err := checkpoint.Load(testContext, provenance)
	if err != nil {
		t.Fatalf("load completed run: %v", err)
	}
	if len(snapshot.Outstanding) != 0 || snapshot.Counters.Pending != 0 ||
		snapshot.Tally.Fetched != completions {
		t.Fatalf(
			"completed run = outstanding %d pending %d fetched %d",
			len(snapshot.Outstanding),
			snapshot.Counters.Pending,
			snapshot.Tally.Fetched,
		)
	}
}

func TestFailedPageCompletionDoesNotRepeatItsBatchPeerEffects(t *testing.T) {
	checkpoint := openTestCheckpoint(t, testCheckpointPath(t))
	provenance := []byte("completion-batch-failure")
	pages := beginCompletionBatchRun(t, checkpoint, provenance, 3)
	saturated, failing, surviving := pages[0], pages[1], pages[2]
	if err := checkpoint.CompletePage(
		testContext,
		provenance,
		saturated.URL,
		PageCompletion{Tally: yagocrawlcontract.CrawlRunTally{Fetched: math.MaxUint64}},
	); err != nil {
		t.Fatalf("saturate fetched tally: %v", err)
	}
	checkpoint.database.MaxBatchDelay = time.Second
	checkpoint.database.MaxBatchSize = 2
	results := completePagesConcurrently(checkpoint, provenance, map[string]PageCompletion{
		failing.URL:   {Tally: yagocrawlcontract.CrawlRunTally{Fetched: 1}},
		surviving.URL: {Tally: yagocrawlcontract.CrawlRunTally{Indexed: 1}},
	})
	requireErrorIs(t, results[failing.URL], ErrCorruptCheckpoint)
	if results[surviving.URL] != nil {
		t.Fatalf("surviving completion failed with its batch peer: %v", results[surviving.URL])
	}
	snapshot, err := checkpoint.Load(testContext, provenance)
	if err != nil {
		t.Fatalf("load after batch failure: %v", err)
	}
	if snapshot.Counters.Pending != 1 || len(snapshot.Outstanding) != 1 ||
		snapshot.Outstanding[0].URL != failing.URL {
		t.Fatalf(
			"pending after batch failure = %d, outstanding = %+v",
			snapshot.Counters.Pending,
			snapshot.Outstanding,
		)
	}
	if snapshot.Tally.Indexed != 1 || snapshot.Tally.Fetched != math.MaxUint64 {
		t.Fatalf("tally after batch failure = %+v", snapshot.Tally)
	}
}

func TestRepeatedPageCompletionLeavesRecordedEffectsUnchanged(t *testing.T) {
	checkpoint := openTestCheckpoint(t, testCheckpointPath(t))
	provenance := []byte("completion-batch-repeat")
	pages := beginCompletionBatchRun(t, checkpoint, provenance, 2)
	completion := PageCompletion{Tally: yagocrawlcontract.CrawlRunTally{Fetched: 1}}
	for range 2 {
		if err := checkpoint.CompletePage(
			testContext,
			provenance,
			pages[0].URL,
			completion,
		); err != nil {
			t.Fatalf("complete page: %v", err)
		}
	}
	snapshot, err := checkpoint.Load(testContext, provenance)
	if err != nil {
		t.Fatalf("load after repeated completion: %v", err)
	}
	if snapshot.Counters.Pending != 1 || snapshot.Tally.Fetched != 1 {
		t.Fatalf(
			"repeated completion changed pending %d fetched %d",
			snapshot.Counters.Pending,
			snapshot.Tally.Fetched,
		)
	}
}

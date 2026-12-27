package searchindex

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blevesearch/bleve/v2"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

type filterUpgradeAdmission struct {
	checks atomic.Int64
	limit  atomic.Int64
	err    error
}

func (admission *filterUpgradeAdmission) CheckGrowth() error {
	if admission.checks.Add(1) > admission.limit.Load() {
		return admission.err
	}
	return nil
}

type filterUpgradeIndexProbe struct {
	bleveIndexContract
	batchErr error
}

type filterUpgradeShardProbe struct {
	bleveIndexContract
	number int
	writes *[]int
}

func (probe filterUpgradeShardProbe) Batch(batch *bleve.Batch) error {
	*probe.writes = append(*probe.writes, probe.number)
	if err := probe.bleveIndexContract.Batch(batch); err != nil {
		return fmt.Errorf("write probe batch: %w", err)
	}
	return nil
}

type filterUpgradeShardAdmission struct {
	writes *[]int
	counts []int
}

func (admission *filterUpgradeShardAdmission) CheckGrowth() error {
	admission.counts = append(admission.counts, len(*admission.writes))
	return nil
}

func TestBleveFilterUpgradePauseForBatch(t *testing.T) {
	for _, test := range []struct{ batch, pause time.Duration }{
		{25 * time.Millisecond, 100 * time.Millisecond},
		{100 * time.Millisecond, 100 * time.Millisecond},
		{3 * time.Second, 3 * time.Second},
	} {
		if got := bleveFilterUpgradePauseForBatch(test.batch); got != test.pause {
			t.Fatalf("batch duration %v: pause = %v, want %v", test.batch, got, test.pause)
		}
	}
}

func TestBleveFilterUpgradeUsesOneShardPerBatch(t *testing.T) {
	documents := filterBudgetDocuments()[:32]
	index := newFilterUpgradeFixture(t, documents)
	var writes []int
	for number, shard := range index.shards {
		index.shards[number] = filterUpgradeShardProbe{
			bleveIndexContract: shard,
			number:             number,
			writes:             &writes,
		}
	}
	admission := &filterUpgradeShardAdmission{writes: &writes}
	upgraded, err := index.upgradeBleveFilters(t.Context(), admission, time.Millisecond)
	if err != nil || upgraded != len(documents) {
		t.Fatalf("upgrade = %d, %v", upgraded, err)
	}
	admission.counts = append(admission.counts, len(writes))
	for position := 1; position < len(admission.counts); position++ {
		if commits := admission.counts[position] - admission.counts[position-1]; commits != 1 {
			t.Fatalf("shard commits in upgrade batch = %d, want 1", commits)
		}
	}
}

type filterUpgradeSizeProbe struct {
	bleveIndexContract
	textSizes map[string]int
	batches   [][]string
}

func (probe *filterUpgradeSizeProbe) Batch(batch *bleve.Batch) error {
	var ids []string
	for _, line := range strings.Split(batch.String(), "\n") {
		if strings.HasPrefix(line, "\tINDEX - '") && strings.HasSuffix(line, "'") {
			ids = append(ids, strings.TrimSuffix(strings.TrimPrefix(line, "\tINDEX - '"), "'"))
		}
	}
	probe.batches = append(probe.batches, ids)
	if err := probe.bleveIndexContract.Batch(batch); err != nil {
		return fmt.Errorf("write probe batch: %w", err)
	}
	return nil
}

func TestBleveFilterUpgradeBoundsBatchText(t *testing.T) {
	const maximumText = 4 << 20
	const individualText = 1 << 20
	var documents []documentstore.Document
	for ordinal := 0; len(documents) < 6; ordinal++ {
		document := documentstore.Document{
			NormalizedURL: fmt.Sprintf("https://upgrade.invalid/large/%03d", ordinal),
			Title:         "amber lantern", ExtractedText: strings.Repeat("a", individualText),
		}
		if diskShardNumber(make([]bleve.Index, diskShardCount), documentID(document)) == 0 {
			documents = append(documents, document)
		}
	}
	index := newFilterUpgradeFixture(t, documents)
	probe := &filterUpgradeSizeProbe{
		bleveIndexContract: index.shards[0],
		textSizes:          map[string]int{},
	}
	for _, document := range documents {
		probe.textSizes[documentID(document)] = len(document.ExtractedText)
	}
	index.shards[0] = probe
	upgraded, err := index.upgradeBleveFilters(t.Context(), nil, time.Millisecond)
	if err != nil || upgraded != len(documents) {
		t.Fatalf("upgrade = %d, %v", upgraded, err)
	}
	for _, batch := range probe.batches {
		total := 0
		for _, id := range batch {
			total += probe.textSizes[id]
		}
		if total > maximumText {
			t.Fatalf("batch text = %d bytes, want at most %d", total, maximumText)
		}
	}
	if len(probe.batches) < 2 {
		t.Fatalf("batches = %d, want at least 2", len(probe.batches))
	}
	if reads := index.documents.(*fakeDocumentDirectory).loads; reads != len(documents) {
		t.Fatalf("document reads = %d, want %d", reads, len(documents))
	}
}

func TestBleveFilterUpgradeAcceptsOversizedSingleDocument(t *testing.T) {
	document := documentstore.Document{
		NormalizedURL: "https://upgrade.invalid/oversized",
		Title:         "amber lantern",
		ExtractedText: strings.Repeat("a", bleveFilterUpgradeBatchTextBytes+1),
	}
	index := newFilterUpgradeFixture(t, []documentstore.Document{document})
	number := diskShardNumber(index.shards, documentID(document))
	probe := &filterUpgradeSizeProbe{
		bleveIndexContract: index.shards[number],
		textSizes:          map[string]int{},
	}
	index.shards[number] = probe
	upgraded, err := index.upgradeBleveFilters(t.Context(), nil, time.Millisecond)
	if err != nil || upgraded != 1 || len(probe.batches) != 1 || len(probe.batches[0]) != 1 {
		t.Fatalf("oversized upgrade = %d, batches %v, error %v", upgraded, probe.batches, err)
	}
	if reads := index.documents.(*fakeDocumentDirectory).loads; reads != 1 {
		t.Fatalf("document reads = %d, want 1", reads)
	}
}

func (probe filterUpgradeIndexProbe) Batch(batch *bleve.Batch) error {
	if probe.batchErr != nil {
		return probe.batchErr
	}
	if err := probe.bleveIndexContract.Batch(batch); err != nil {
		return fmt.Errorf("write probe batch: %w", err)
	}
	return nil
}

type synchronizedFilterDirectory struct {
	mu             sync.Mutex
	document       documentstore.Document
	found          bool
	read           chan struct{}
	resume         chan struct{}
	presenceRead   chan struct{}
	presenceResume chan struct{}
}

func (directory *synchronizedFilterDirectory) Document(
	ctx context.Context,
	_ string,
) (documentstore.Document, bool, error) {
	directory.mu.Lock()
	document, found := directory.document, directory.found
	directory.mu.Unlock()
	close(directory.read)
	select {
	case <-directory.resume:
		return document, found, nil
	case <-ctx.Done():
		return documentstore.Document{}, false, fmt.Errorf("read context: %w", ctx.Err())
	}
}

func (directory *synchronizedFilterDirectory) Count(context.Context) (int, error) {
	return 1, nil
}

func (directory *synchronizedFilterDirectory) DocumentExists(
	ctx context.Context,
	_ string,
) (bool, error) {
	directory.mu.Lock()
	found := directory.found
	directory.mu.Unlock()
	if directory.presenceRead != nil {
		close(directory.presenceRead)
		select {
		case <-directory.presenceResume:
		case <-ctx.Done():
			return false, fmt.Errorf("presence context: %w", ctx.Err())
		}
	}
	return found, nil
}

func (directory *synchronizedFilterDirectory) replace(document documentstore.Document, found bool) {
	directory.mu.Lock()
	defer directory.mu.Unlock()
	directory.document, directory.found = document, found
}

func TestBleveFilterUpgradePreparesDocumentsBeforeMutationLock(t *testing.T) {
	document := filterParityDocuments()[0]
	document.Headings = []string{"original heading"}
	index := newFilterUpgradeFixture(t, []documentstore.Document{document})
	want, err := newBleveFilterDocument(document)
	if err != nil {
		t.Fatal(err)
	}
	index.mutationMu.Lock()
	stored, skip, err := index.readBleveFilterUpgradeDocument(t.Context(), documentID(document))
	if err == nil && !skip {
		document.Headings[0] = "replacement heading"
	}
	index.mutationMu.Unlock()
	if err != nil || skip {
		t.Fatalf("read upgrade document: skipped %t, error %v", skip, err)
	}
	written, skipped, err := index.commitBleveFilterUpgrade(
		t.Context(),
		[]bleveFilterUpgradeDocument{stored},
	)
	if err != nil || written != 1 || skipped != 0 {
		t.Fatalf("commit upgrade document: written %d, skipped %d, error %v", written, skipped, err)
	}
	held, err := diskShard(index.shards, documentID(document)).Document(documentID(document))
	if err != nil || held == nil || filterUpgradeCandidate(held) != want.Candidate {
		t.Fatalf("prepared candidate changed after the read: document %v, error %v", held, err)
	}
}

func TestBleveFilterUpgradeDefersPreparationErrorsUntilRecheck(t *testing.T) {
	for _, current := range []bool{false, true} {
		t.Run(fmt.Sprintf("current=%t", current), func(t *testing.T) {
			assertFilterUpgradePreparationRecheck(t, current)
		})
	}
}

func assertFilterUpgradePreparationRecheck(t *testing.T, current bool) {
	t.Helper()
	document := filterParityDocuments()[0]
	index := newFilterUpgradeFixture(t, []documentstore.Document{document})
	invalid := document
	invalid.FirstSeenAt = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	index.documents.(*fakeDocumentDirectory).documents[documentID(document)] = invalid
	stored, skip, err := index.readBleveFilterUpgradeDocument(
		t.Context(),
		documentID(document),
	)
	if err != nil || skip {
		t.Fatalf("read upgrade document: skipped %t, error %v", skip, err)
	}
	if current {
		if err := index.Index(t.Context(), document); err != nil {
			t.Fatal(err)
		}
	}
	written, skipped, err := index.commitBleveFilterUpgrade(
		t.Context(),
		[]bleveFilterUpgradeDocument{stored},
	)
	if current && (err != nil || written != 0 || skipped != 0) {
		t.Fatalf(
			"current document: written %d, skipped %d, error %v",
			written,
			skipped,
			err,
		)
	}
	if !current && (err != nil || written != 0 || skipped != 1) {
		t.Fatalf(
			"invalid document: written %d, skipped %d, error %v",
			written,
			skipped,
			err,
		)
	}
}

func TestBleveFilterUpgradeSerializesIndexMutations(t *testing.T) {
	for _, action := range []string{"update", "delete"} {
		t.Run(action, func(t *testing.T) {
			assertFilterUpgradeSerializesMutation(t, action)
		})
	}
}

func assertFilterUpgradeSerializesMutation(t *testing.T, action string) {
	t.Helper()
	original := filterParityDocuments()[0]
	index := newFilterUpgradeFixture(t, []documentstore.Document{original})
	directory := &synchronizedFilterDirectory{
		document: original,
		found:    true,
		read:     make(chan struct{}),
		resume:   make(chan struct{}),
	}
	index.documents = directory
	upgradeDone := make(chan error, 1)
	go func() {
		_, _, err := testUpgradeBleveFilterBatch(
			index,
			t.Context(),
			[]string{documentID(original)},
		)
		upgradeDone <- err
	}()
	<-directory.read
	replacement := original
	replacement.Title = "amber lantern replacement"
	replacement.Language = "de"
	directory.replace(replacement, action == "update")
	mutationDone := make(chan error, 1)
	go func() {
		if action == "update" {
			mutationDone <- index.Index(t.Context(), replacement)
		} else {
			mutationDone <- index.Delete(t.Context(), documentID(original))
		}
	}()
	select {
	case err := <-mutationDone:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Error("index mutation blocked during the stored document read")
		close(directory.resume)
		<-mutationDone
		<-upgradeDone
		return
	}
	close(directory.resume)
	if err := <-upgradeDone; err != nil {
		t.Fatal(err)
	}
	held, err := diskShard(
		index.shards,
		documentID(original),
	).Document(documentID(original))
	if err != nil {
		t.Fatal(err)
	}
	if action == "delete" {
		if held != nil {
			t.Fatal("deleted document was restored")
		}
		return
	}
	current, err := newBleveFilterDocument(replacement)
	if err != nil || held == nil || filterUpgradeCandidate(held) != current.Candidate {
		t.Fatalf("replacement indexed revision = %v, %v", held, err)
	}
}

func TestBleveFilterUpgradeKeepsStoredDocumentAfterOrphanRead(t *testing.T) {
	for _, writeFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("index_before_recheck_%t", writeFirst), func(t *testing.T) {
			assertFilterUpgradeKeepsStoredDocument(t, writeFirst)
		})
	}
}

func assertFilterUpgradeKeepsStoredDocument(t *testing.T, writeFirst bool) {
	t.Helper()
	document := filterParityDocuments()[0]
	index := newFilterUpgradeFixture(t, []documentstore.Document{document})
	directory := &synchronizedFilterDirectory{
		read:           make(chan struct{}),
		resume:         make(chan struct{}),
		presenceRead:   make(chan struct{}),
		presenceResume: make(chan struct{}),
	}
	index.documents = directory
	index.documentPresence = directory
	upgradeDone := make(chan error, 1)
	go func() {
		_, _, err := testUpgradeBleveFilterBatch(
			index,
			t.Context(),
			[]string{documentID(document)},
		)
		upgradeDone <- err
	}()
	<-directory.read
	close(directory.resume)
	<-directory.presenceRead
	directory.replace(document, true)
	if writeFirst {
		if err := index.Index(t.Context(), document); err != nil {
			t.Fatal(err)
		}
	}
	close(directory.presenceResume)
	if err := <-upgradeDone; err != nil {
		t.Fatal(err)
	}
	if !writeFirst {
		if err := index.Index(t.Context(), document); err != nil {
			t.Fatal(err)
		}
	}
	held, err := diskShard(
		index.shards,
		documentID(document),
	).Document(documentID(document))
	current, currentErr := newBleveFilterDocument(document)
	if err != nil || currentErr != nil || held == nil ||
		filterUpgradeCandidate(held) != current.Candidate {
		t.Fatalf("document after first index write = %v, %v, %v", held, err, currentErr)
	}
}

func TestBleveFilterUpgradeRetriesStoragePressure(t *testing.T) {
	documents := filterBudgetDocuments()[:32]
	index := newFilterUpgradeFixture(t, documents)
	admission := &filterUpgradeAdmission{err: errors.New("storage pressure")}
	admission.limit.Store(1)
	done := make(chan error, 1)
	go func() {
		_, err := index.upgradeBleveFilters(t.Context(), admission, 10*time.Millisecond)
		done <- err
	}()
	deadline := time.After(5 * time.Second)
	for admission.checks.Load() < 2 {
		select {
		case <-deadline:
			t.Fatal("upgrade did not reach storage pressure")
		case <-time.After(5 * time.Millisecond):
		}
	}
	hits := filterParityHits(
		t,
		index.alias,
		bleveFilterTerm(bleveFilterSchemaField, bleveFilterSchema),
	)
	expected := firstFilterUpgradeShardSize(index, documents)
	if len(hits) != expected || expected == 0 || expected >= len(documents) {
		t.Fatalf("versioned documents during pressure = %d, want %d", len(hits), expected)
	}
	admission.limit.Store(1_000_000)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("filter upgrade did not resume")
	}
	complete, err := index.bleveFilterUpgradeComplete(t.Context())
	if err != nil || !complete {
		t.Fatalf("upgrade complete = %t, %v", complete, err)
	}
	before := index.documents.(*fakeDocumentDirectory).loads
	upgraded, err := index.upgradeBleveFilters(t.Context(), nil, time.Millisecond)
	if err != nil || upgraded != 0 || index.documents.(*fakeDocumentDirectory).loads != before {
		t.Fatalf("unchanged upgrade = %d, %v", upgraded, err)
	}
}

func firstFilterUpgradeShardSize(index *BleveDiskIndex, documents []documentstore.Document) int {
	first := len(index.shards)
	for _, document := range documents {
		first = min(first, diskShardNumber(index.shards, documentID(document)))
	}
	count := 0
	for _, document := range documents {
		if diskShardNumber(index.shards, documentID(document)) == first {
			count++
		}
	}
	return count
}

func TestBleveFilterUpgradeStartsOnlyForExistingIndexWithStoredDocuments(t *testing.T) {
	for _, test := range []struct {
		name     string
		existing bool
		stored   bool
		upgrade  bool
	}{
		{name: "new without stored documents"},
		{name: "new with stored documents", stored: true},
		{name: "existing without stored documents", existing: true},
		{name: "existing with stored documents", existing: true, stored: true, upgrade: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			checkBleveFilterUpgradeStartup(t, test.existing, test.stored, test.upgrade)
		})
	}
}

func checkBleveFilterUpgradeStartup(t *testing.T, existing, withStored, upgrade bool) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "upgrade.bleve")
	directory := newFakeDocumentDirectory()
	if existing {
		index, err := NewBleveDiskIndex(t.Context(), path, directory, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := index.Close(); err != nil {
			t.Fatal(err)
		}
	}
	var stored documentstore.StoredDocuments
	if withStored {
		stored = &fakeStoredDocuments{}
	}
	index, err := NewBleveDiskIndex(t.Context(), path, directory, stored)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	if started := index.filterUpgradeDone != nil; started != upgrade {
		t.Fatalf("upgrade started = %t, want %t", started, upgrade)
	}
}

func TestBleveFilterUpgradeRestartReadsOnlyMissingEntries(t *testing.T) {
	documents := filterBudgetDocuments()[:32]
	directory := newFakeDocumentDirectory(documents...)
	path := filepath.Join(t.TempDir(), "restart.bleve")
	index, err := NewBleveDiskIndex(t.Context(), path, directory, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, document := range documents {
		legacy, err := bleveDocumentFromStore(document)
		if err != nil {
			t.Fatal(err)
		}
		if err := diskShard(
			index.shards,
			documentID(document),
		).Index(documentID(document), legacy); err != nil {
			t.Fatal(err)
		}
	}
	ids, err := index.bleveFilterUpgradePage(t.Context(), nil)
	if err != nil || len(ids) != len(documents) {
		t.Fatalf("upgrade page = %d, %v", len(ids), err)
	}
	if _, _, err := testUpgradeBleveFilterBatch(index, t.Context(), ids[:16]); err != nil {
		t.Fatal(err)
	}
	if err := index.Close(); err != nil {
		t.Fatal(err)
	}
	directory.loads = 0
	index, err = NewBleveDiskIndex(
		t.Context(),
		path,
		directory,
		&fakeStoredDocuments{documents: documents},
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	select {
	case <-index.filterUpgradeDone:
	case <-time.After(5 * time.Second):
		t.Fatal("filter upgrade did not finish after restart")
	}
	if directory.loads != 16 {
		t.Fatalf("document reads after restart = %d, want 16", directory.loads)
	}
	complete, err := index.bleveFilterUpgradeComplete(t.Context())
	if err != nil || !complete {
		t.Fatalf("upgrade complete = %t, %v", complete, err)
	}
}

func TestBleveFilterUpgradePagesAllMissingEntries(t *testing.T) {
	documents := make([]documentstore.Document, bleveFilterUpgradePageDocuments+7)
	for position := range documents {
		documents[position] = documentstore.Document{
			NormalizedURL: fmt.Sprintf("https://upgrade.invalid/%06d", position),
			Title:         "amber lantern",
		}
	}
	index := newFilterUpgradeFixture(t, documents)
	first, err := index.bleveFilterUpgradePage(t.Context(), nil)
	if err != nil || len(first) != bleveFilterUpgradePageDocuments {
		t.Fatalf("first page = %d, %v", len(first), err)
	}
	last, err := index.bleveFilterUpgradePage(t.Context(), []string{first[len(first)-1]})
	if err != nil || len(last) != 7 {
		t.Fatalf("last page = %d, %v", len(last), err)
	}
	upgraded, err := index.upgradeBleveFilters(t.Context(), nil, time.Millisecond)
	if err != nil || upgraded != len(documents) {
		t.Fatalf("paged upgrade = %d, %v, want %d", upgraded, err, len(documents))
	}
	complete, err := index.bleveFilterUpgradeComplete(t.Context())
	if err != nil || !complete {
		t.Fatalf("upgrade complete = %t, %v", complete, err)
	}
	remaining, err := index.bleveFilterUpgradePage(t.Context(), nil)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("remaining entries = %d, %v", len(remaining), err)
	}
}

func TestBleveFilterUpgradePropagatesFailures(t *testing.T) {
	document := filterBudgetDocuments()[0]
	index := newFilterUpgradeFixture(t, []documentstore.Document{document})
	failure := errors.New("upgrade failure")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := testUpgradeBleveFilterBatch(
		index,
		ctx,
		[]string{documentID(document)},
	); !errors.Is(
		err,
		context.Canceled,
	) {
		t.Fatalf("canceled batch error = %v", err)
	}
	directory := index.documents.(*fakeDocumentDirectory)
	directory.err = failure
	if _, _, err := testUpgradeBleveFilterBatch(
		index,
		t.Context(),
		[]string{documentID(document)},
	); !errors.Is(
		err,
		failure,
	) {
		t.Fatalf("document error = %v", err)
	}
	directory.err = nil
	number := diskShardNumber(index.shards, documentID(document))
	original := index.shards[number]
	index.shards[number] = filterUpgradeIndexProbe{bleveIndexContract: original, batchErr: failure}
	if _, _, err := testUpgradeBleveFilterBatch(
		index,
		t.Context(),
		[]string{documentID(document)},
	); !errors.Is(
		err,
		failure,
	) {
		t.Fatalf("index write error = %v", err)
	}
	index.shards[number] = original
	if upgraded, _, err := testUpgradeBleveFilterBatch(
		index,
		t.Context(),
		[]string{documentID(document)},
	); err != nil ||
		upgraded != 1 {
		t.Fatalf("recovered upgrade = %d, %v", upgraded, err)
	}
}

func TestBleveFilterUpgradeRecheckCancelsDuringSearchAdmission(t *testing.T) {
	document := filterBudgetDocuments()[0]
	index := newFilterUpgradeFixture(t, []documentstore.Document{document})
	index.searchReadAdmission = make(chan struct{}, 1)
	index.searchReadAdmission <- struct{}{}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	if _, _, err := testUpgradeBleveFilterBatch(
		index,
		ctx,
		[]string{documentID(document)},
	); !errors.Is(
		err,
		context.DeadlineExceeded,
	) {
		t.Fatalf("blocked upgrade error = %v", err)
	}
	<-index.searchReadAdmission
	if written, skipped, err := testUpgradeBleveFilterBatch(
		index,
		t.Context(),
		[]string{documentID(document)},
	); err != nil || written != 1 ||
		skipped != 0 {
		t.Fatalf("resumed upgrade = %d, %d, %v", written, skipped, err)
	}
}

func TestBleveFilterUpgradeCloseCancelsStorageWait(t *testing.T) {
	document := filterBudgetDocuments()[0]
	index := newFilterUpgradeFixture(t, []documentstore.Document{document})
	admission := &filterUpgradeAdmission{err: errors.New("storage pressure")}
	index.startBleveFilterUpgrade(admission)
	deadline := time.After(2 * time.Second)
	for admission.checks.Load() == 0 {
		select {
		case <-deadline:
			t.Fatal("filter upgrade did not check storage")
		case <-time.After(5 * time.Millisecond):
		}
	}
	closed := make(chan error, 1)
	go func() { closed <- index.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("filter upgrade wait did not stop")
	}
}

func testUpgradeBleveFilterBatch(
	index *BleveDiskIndex,
	ctx context.Context,
	ids []string,
) (int, int, error) {
	documents := make([]bleveFilterUpgradeDocument, 0, len(ids))
	skipped := 0
	for _, id := range ids {
		document, skip, err := index.readBleveFilterUpgradeDocument(ctx, id)
		if err != nil {
			return 0, skipped, err
		}
		if skip {
			skipped++
		} else {
			documents = append(documents, document)
		}
	}
	if len(documents) == 0 {
		return 0, skipped, nil
	}
	written, unprepared, err := index.commitBleveFilterUpgrade(ctx, documents)
	return written, skipped + unprepared, err
}

func newFilterUpgradeFixture(t *testing.T, documents []documentstore.Document) *BleveDiskIndex {
	t.Helper()
	index, err := NewBleveDiskIndex(
		t.Context(),
		t.TempDir(),
		newFakeDocumentDirectory(documents...),
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	for _, document := range documents {
		legacy, err := bleveDocumentFromStore(document)
		if err != nil {
			t.Fatal(err)
		}
		if err := diskShard(
			index.shards,
			documentID(document),
		).Index(documentID(document), legacy); err != nil {
			t.Fatal(err)
		}
	}
	return index
}

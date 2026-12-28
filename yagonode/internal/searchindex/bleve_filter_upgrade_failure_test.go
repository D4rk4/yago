package searchindex

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/blevesearch/bleve/v2"
	bleveindex "github.com/blevesearch/bleve_index_api"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

type filterUpgradeReaderSource struct {
	bleveindex.Index
	reader bleveindex.IndexReader
	err    error
}

func (s filterUpgradeReaderSource) Reader() (bleveindex.IndexReader, error) {
	return s.reader, s.err
}

type filterUpgradePresenceDirectory struct {
	*fakeDocumentDirectory
	present bool
}

func (d filterUpgradePresenceDirectory) DocumentExists(context.Context, string) (bool, error) {
	return d.present, nil
}

type filterUpgradePageFault struct {
	bleveIndexContract
	err    error
	failed bool
	cancel context.CancelFunc
}

func (p filterUpgradePageFault) SearchInContext(
	ctx context.Context,
	req *bleve.SearchRequest,
) (*bleve.SearchResult, error) {
	if p.err != nil {
		return nil, p.err
	}
	result, err := p.bleveIndexContract.SearchInContext(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("search page: %w", err)
	}
	if p.failed {
		result.Status = &bleve.SearchStatus{Total: 1, Failed: 1}
	}
	if p.cancel != nil {
		p.cancel()
	}
	return result, nil
}

func TestBleveFilterUpgradeCompletePropagatesReaderFailures(t *testing.T) {
	failure := errors.New("synthetic reader failure")
	for name, shard := range map[string]bleve.Index{
		"advanced": advancedBleveIndexProbe{advancedError: failure},
		"reader":   advancedBleveIndexProbe{implementation: filterUpgradeReaderSource{err: failure}},
		"count": advancedBleveIndexProbe{implementation: filterUpgradeReaderSource{
			reader: filterSchemaReaderProbe{err: failure, IndexReader: &differentBleveReadCacheReaderProbe{}},
		}},
		"close": advancedBleveIndexProbe{implementation: filterUpgradeReaderSource{
			reader: filterSchemaReaderProbe{
				IndexReader: &differentBleveReadCacheReaderProbe{closeError: failure},
				terms:       &bleveSearchDeadlineTermReaderProbe{},
			},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			index := &BleveDiskIndex{shards: []bleve.Index{shard}}
			if complete, err := index.bleveFilterUpgradeComplete(
				t.Context(),
			); complete ||
				!errors.Is(err, failure) {
				t.Fatalf("complete=%t error=%v", complete, err)
			}
		})
	}
}

func TestBleveFilterUpgradePageRejectsFailuresAndClosedIndex(t *testing.T) {
	source := filterParityDocuments()[0]
	index := newFilterUpgradeFixture(t, []documentstore.Document{source})
	original := index.alias
	failure := errors.New("synthetic page failure")
	for name, probe := range map[string]filterUpgradePageFault{
		"read":  {bleveIndexContract: original, err: failure},
		"shard": {bleveIndexContract: original, failed: true},
	} {
		t.Run(name, func(t *testing.T) {
			index.alias = probe
			want := failure
			if probe.failed {
				want = errIncompleteBleveSearch
			}
			if _, err := index.upgradeBleveFilters(
				t.Context(),
				nil,
				time.Millisecond,
			); !errors.Is(
				err,
				want,
			) {
				t.Fatalf("upgrade page error=%v", err)
			}
			if _, err := index.bleveFilterUpgradeMissing(
				t.Context(),
				[]string{documentID(source)},
			); !errors.Is(
				err,
				want,
			) {
				t.Fatalf("upgrade recheck error=%v", err)
			}
		})
	}
	index.alias = original
	if ids, err := index.bleveFilterUpgradePage(t.Context(), nil); err != nil || len(ids) != 1 {
		t.Fatalf("recovered page=%v error=%v", ids, err)
	}
	index.mu.Lock()
	index.closed = true
	index.mu.Unlock()
	if _, err := index.bleveFilterUpgradePage(t.Context(), nil); err == nil {
		t.Fatal("closed index returned an upgrade page")
	}
	if _, _, err := index.commitBleveFilterUpgrade(t.Context(), nil); err == nil {
		t.Fatal("closed index accepted an upgrade batch")
	}
	index.mu.Lock()
	index.closed = false
	index.mu.Unlock()
}

func TestBleveFilterUpgradeRetainsUnreadablePresence(t *testing.T) {
	source := filterParityDocuments()[0]
	index := newFilterUpgradeFixture(t, []documentstore.Document{source})
	directory := index.documents.(*fakeDocumentDirectory)
	delete(directory.documents, documentID(source))
	index.documentPresence = filterUpgradePresenceDirectory{
		fakeDocumentDirectory: directory,
		present:               true,
	}
	if written, skipped, err := index.upgradeBleveFilterGroup(
		t.Context(),
		[]string{documentID(source)},
		nil,
		time.Millisecond,
	); err != nil || written != 0 ||
		skipped != 1 {
		t.Fatalf("unreadable group written=%d skipped=%d error=%v", written, skipped, err)
	}
	if held, err := diskShard(
		index.shards,
		documentID(source),
	).Document(documentID(source)); err != nil ||
		held == nil {
		t.Fatalf("unreadable entry=%v error=%v", held, err)
	}
}

func TestBleveFilterUpgradeGroupRetainsEntriesAfterBatchFailure(t *testing.T) {
	for _, oversized := range []bool{false, true} {
		t.Run(fmt.Sprintf("oversized=%t", oversized), func(t *testing.T) {
			checkBleveFilterUpgradeGroupBatchFailure(t, oversized)
		})
	}
}

func checkBleveFilterUpgradeGroupBatchFailure(t *testing.T, oversized bool) {
	t.Helper()
	first := filterParityDocuments()[0]
	if oversized {
		first.ExtractedText = strings.Repeat(" ", bleveFilterUpgradeBatchTextBytes/2+1)
		assertFilterUpgradeBodyHasNoTokens(t, first)
	}
	documents := make([]documentstore.Document, bleveFilterUpgradeBatchDocuments+1)
	if oversized {
		documents = documents[:2]
	}
	for position := range documents {
		documents[position] = first
		documents[position].NormalizedURL = fmt.Sprintf(
			"https://upgrade.invalid/failure/%03d",
			position,
		)
	}
	legacy := append([]documentstore.Document(nil), documents...)
	if oversized {
		for position := range legacy {
			legacy[position].ExtractedText = ""
		}
	}
	index := newFilterUpgradeFixture(t, legacy)
	if oversized {
		for _, document := range documents {
			index.documents.(*fakeDocumentDirectory).documents[documentID(document)] = document
		}
	}
	failure := errors.New("synthetic batch failure")
	original := index.shards[0]
	index.shards[0] = filterUpgradeIndexProbe{bleveIndexContract: original, batchErr: failure}
	ids := make([]string, len(documents))
	for position, document := range documents {
		ids[position] = documentID(document)
	}
	written, skipped, err := index.upgradeBleveFilterGroup(t.Context(), ids, nil, time.Millisecond)
	if written != 0 || skipped != 0 || !errors.Is(err, failure) {
		t.Fatalf("failed group written=%d skipped=%d error=%v", written, skipped, err)
	}
	index.shards[0] = original
	missing, err := index.bleveFilterUpgradeMissing(t.Context(), ids)
	if err != nil || len(missing) != len(ids) {
		t.Fatalf("remaining entries=%d error=%v, want %d", len(missing), err, len(ids))
	}
	written, skipped, err = index.upgradeBleveFilterGroup(t.Context(), ids, nil, time.Millisecond)
	if err != nil || written != len(ids) || skipped != 0 {
		t.Fatalf("recovered group written=%d skipped=%d error=%v", written, skipped, err)
	}
	missing, err = index.bleveFilterUpgradeMissing(t.Context(), ids)
	if err != nil || len(missing) != 0 {
		t.Fatalf("entries after recovery=%d error=%v", len(missing), err)
	}
}

func assertFilterUpgradeBodyHasNoTokens(t *testing.T, document documentstore.Document) {
	t.Helper()
	indexMapping, err := newSearchIndexMapping()
	if err != nil {
		t.Fatal(err)
	}
	analyzer := detectDocumentAnalyzer(analyzerDetectionText(document), document.Language)
	tokens := indexMapping.AnalyzerNamed(analyzer).Analyze([]byte(document.ExtractedText))
	t.Logf(
		"body analyzer=%s bytes=%d tokens=%d",
		analyzer,
		len(document.ExtractedText),
		len(tokens),
	)
	if len(tokens) != 0 {
		t.Fatalf("space-only body has %d tokens, want zero", len(tokens))
	}
}

func TestBleveFilterUpgradeBatchStopsOnCancellationAfterRecheck(t *testing.T) {
	source := filterParityDocuments()[0]
	index := newFilterUpgradeFixture(t, []documentstore.Document{source})
	stored, skip, err := index.readBleveFilterUpgradeDocument(t.Context(), documentID(source))
	if err != nil || skip {
		t.Fatalf("upgrade read skipped=%t error=%v", skip, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	index.alias = filterUpgradePageFault{bleveIndexContract: index.alias, cancel: cancel}
	if written, skipped, err := index.commitBleveFilterUpgrade(
		ctx,
		[]bleveFilterUpgradeDocument{stored},
	); written != 0 || skipped != 0 ||
		!errors.Is(err, context.Canceled) {
		t.Fatalf("canceled batch written=%d skipped=%d error=%v", written, skipped, err)
	}
}

func TestBleveFilterUpgradeBatchStopsOnStorageWait(t *testing.T) {
	source := filterParityDocuments()[0]
	index := newFilterUpgradeFixture(t, []documentstore.Document{source})
	stored, skip, err := index.readBleveFilterUpgradeDocument(t.Context(), documentID(source))
	if err != nil || skip {
		t.Fatalf("upgrade read skipped=%t error=%v", skip, err)
	}
	admission := &filterUpgradeAdmission{err: errors.New("synthetic storage pressure")}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	written, skipped, err := index.upgradeBleveFilterBatch(
		ctx, []bleveFilterUpgradeDocument{stored}, admission, time.Minute,
	)
	if written != 0 || skipped != 0 || !errors.Is(err, context.Canceled) ||
		admission.checks.Load() != 1 {
		t.Fatalf("storage wait written=%d skipped=%d checks=%d error=%v",
			written, skipped, admission.checks.Load(), err)
	}
	admission.limit.Store(2)
	written, skipped, err = index.upgradeBleveFilterBatch(
		t.Context(), []bleveFilterUpgradeDocument{stored}, admission, time.Millisecond,
	)
	if written != 1 || skipped != 0 || err != nil || admission.checks.Load() != 2 {
		t.Fatalf("storage recovery written=%d skipped=%d checks=%d error=%v",
			written, skipped, admission.checks.Load(), err)
	}
	complete, err := index.bleveFilterUpgradeComplete(t.Context())
	if !complete || err != nil {
		t.Fatalf("storage recovery complete=%t error=%v", complete, err)
	}
}

func TestBleveFilterUpgradeBackgroundReportsFailures(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	failure := errors.New("synthetic upgrade failure")
	index := &BleveDiskIndex{shards: []bleve.Index{advancedBleveIndexProbe{advancedError: failure}}}
	index.startBleveFilterUpgrade(nil)
	<-index.filterUpgradeDone
	if !strings.Contains(logs.String(), bleveFilterUpgradeFailedMessage) ||
		!strings.Contains(logs.String(), failure.Error()) {
		t.Fatalf("schema failure log=%q", logs.String())
	}
	logs.Reset()
	source := filterParityDocuments()[0]
	index = newFilterUpgradeFixture(t, []documentstore.Document{source})
	index.alias = filterUpgradePageFault{bleveIndexContract: index.alias, err: failure}
	index.startBleveFilterUpgrade(nil)
	<-index.filterUpgradeDone
	if !strings.Contains(logs.String(), bleveFilterUpgradeFailedMessage) ||
		!strings.Contains(logs.String(), failure.Error()) {
		t.Fatalf("page failure log=%q", logs.String())
	}
	index.alias = index.alias.(filterUpgradePageFault).bleveIndexContract
	if written, err := index.upgradeBleveFilters(
		t.Context(),
		nil,
		time.Millisecond,
	); err != nil ||
		written != 1 {
		t.Fatalf("recovered upgrade written=%d error=%v", written, err)
	}
	logs.Reset()
	index.startBleveFilterUpgrade(nil)
	<-index.filterUpgradeDone
	if strings.Contains(logs.String(), bleveFilterUpgradeFailedMessage) {
		t.Fatalf("complete index failure log=%q", logs.String())
	}
}

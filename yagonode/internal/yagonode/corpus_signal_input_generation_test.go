package yagonode

import (
	"context"
	"errors"
	"testing"
)

type generationCorpus struct {
	countedCorpus

	generation uint64
}

func (c *generationCorpus) StoredDocumentWriteGeneration() uint64 {
	return c.generation
}

func TestCorpusSignalRefreshSkipsUnchangedCorpus(t *testing.T) {
	corpus := &generationCorpus{
		countedCorpus: countedCorpus{documents: corpusSignalDocuments()},
		generation:    7,
	}
	refresh := &corpusSignalRefresh{documents: corpus}

	refresh.scanAndPublish(t.Context())
	refresh.scanAndPublish(t.Context())
	if got := corpus.scans.Load(); got != 1 {
		t.Fatalf("unchanged corpus scans = %d, want 1", got)
	}

	corpus.generation++
	refresh.scanAndPublish(t.Context())
	if got := corpus.scans.Load(); got != 2 {
		t.Fatalf("changed corpus scans = %d, want 2", got)
	}
}

func TestCorpusSignalRefreshScansWithoutWriteGeneration(t *testing.T) {
	corpus := &countedCorpus{documents: corpusSignalDocuments()}
	refresh := &corpusSignalRefresh{documents: corpus}

	refresh.scanAndPublish(t.Context())
	refresh.scanAndPublish(t.Context())

	if got := corpus.scans.Load(); got != 2 {
		t.Fatalf("corpus without a write generation scans = %d, want 2", got)
	}
}

func TestCorpusSignalRefreshFailedPassRecordsNoGeneration(t *testing.T) {
	failing := &generationCorpus{
		countedCorpus: countedCorpus{err: errors.New("scan failed")},
		generation:    7,
	}
	refresh := &corpusSignalRefresh{documents: failing}
	refresh.scanAndPublish(t.Context())
	refresh.scanAndPublish(t.Context())
	if got := failing.scans.Load(); got != 2 || refresh.scannedInput.recorded {
		t.Fatalf("failed scans = %d, recorded = %t", got, refresh.scannedInput.recorded)
	}

	corpus := &generationCorpus{
		countedCorpus: countedCorpus{documents: corpusSignalDocuments()},
		generation:    7,
	}
	stopped := &corpusSignalRefresh{documents: corpus}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	stopped.scanAndPublish(cancelled)
	stopped.scanAndPublish(t.Context())
	stopped.scanAndPublish(t.Context())
	if got := corpus.scans.Load(); got != 2 {
		t.Fatalf("scans after a cancelled pass = %d, want 2", got)
	}
}

package yagonode

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

type batchedCorpusProbe struct {
	batches       [][]documentstore.Document
	clock         *time.Time
	batchWork     time.Duration
	readErr       error
	continuations []string
	limits        []int
	legacyScans   int
}

func (p *batchedCorpusProbe) StoredDocuments(
	context.Context,
	func(documentstore.Document) (bool, error),
) error {
	p.legacyScans++

	return nil
}

func (p *batchedCorpusProbe) ReadStoredDocumentBatch(
	_ context.Context,
	continuation string,
	limit int,
) (documentstore.StoredDocumentBatch, error) {
	p.continuations = append(p.continuations, continuation)
	p.limits = append(p.limits, limit)
	if p.readErr != nil {
		return documentstore.StoredDocumentBatch{}, p.readErr
	}
	index := len(p.continuations) - 1
	if p.clock != nil {
		*p.clock = p.clock.Add(p.batchWork)
	}
	batch := documentstore.StoredDocumentBatch{Documents: p.batches[index]}
	if index == len(p.batches)-1 {
		batch.Complete = true
	} else {
		batch.Continuation = "after-" + strconv.Itoa(index)
	}

	return batch, nil
}

func batchedCorpusDocuments(batches, size int) [][]documentstore.Document {
	documents := make([][]documentstore.Document, batches)
	for batch := range documents {
		for position := range size {
			documents[batch] = append(documents[batch], documentstore.Document{
				Title: strconv.Itoa(batch) + "/" + strconv.Itoa(position),
			})
		}
	}

	return documents
}

func recordCorpusSignalScanRests(t *testing.T) *[]time.Duration {
	t.Helper()
	original := waitCorpusSignalScanRest
	t.Cleanup(func() { waitCorpusSignalScanRest = original })
	rests := &[]time.Duration{}
	waitCorpusSignalScanRest = func(ctx context.Context, rest time.Duration) error {
		*rests = append(*rests, rest)
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("rest: %w", err)
		}

		return nil
	}

	return rests
}

func TestCorpusSignalDocumentScanReadsBoundedBatchesInOrder(t *testing.T) {
	rests := recordCorpusSignalScanRests(t)
	probe := &batchedCorpusProbe{batches: batchedCorpusDocuments(3, 2)}
	clock := time.Unix(1_700_000_000, 0)
	var visited []string
	err := scanCorpusSignalDocuments(
		t.Context(),
		probe,
		newCorpusSignalScanPacing(func() time.Time { return clock }),
		func(document documentstore.Document) (bool, error) {
			visited = append(visited, document.Title)

			return true, nil
		},
	)
	if err != nil || probe.legacyScans != 0 || len(*rests) != 0 {
		t.Fatalf("batched scan = %v, legacy %d, rests %v", err, probe.legacyScans, *rests)
	}
	if got, want := len(visited), 6; got != want || visited[0] != "0/0" || visited[5] != "2/1" {
		t.Fatalf("visited = %v", visited)
	}
	wantContinuations := []string{"", "after-0", "after-1"}
	for index, continuation := range probe.continuations {
		if continuation != wantContinuations[index] ||
			probe.limits[index] != corpusSignalScanBatchSize {
			t.Fatalf("batch %d = %q/%d", index, continuation, probe.limits[index])
		}
	}
}

func TestCorpusSignalDocumentScanStopsOnVisitorDecision(t *testing.T) {
	recordCorpusSignalScanRests(t)
	probe := &batchedCorpusProbe{batches: batchedCorpusDocuments(3, 2)}
	clock := time.Unix(1_700_000_000, 0)
	pacing := newCorpusSignalScanPacing(func() time.Time { return clock })
	visited := 0
	if err := scanCorpusSignalDocuments(
		t.Context(),
		probe,
		pacing,
		func(documentstore.Document) (bool, error) {
			visited++

			return visited < 3, nil
		},
	); err != nil || visited != 3 || len(probe.continuations) != 2 {
		t.Fatalf(
			"stopped scan = %v, visited %d, batches %d",
			err,
			visited,
			len(probe.continuations),
		)
	}

	sentinel := errors.New("visit failure")
	probe = &batchedCorpusProbe{batches: batchedCorpusDocuments(3, 2)}
	if err := scanCorpusSignalDocuments(
		t.Context(),
		probe,
		pacing,
		func(documentstore.Document) (bool, error) { return true, sentinel },
	); !errors.Is(err, sentinel) || len(probe.continuations) != 1 {
		t.Fatalf("visitor error = %v, batches %d", err, len(probe.continuations))
	}
}

func TestCorpusSignalDocumentScanReportsBatchReadError(t *testing.T) {
	sentinel := errors.New("batch failure")
	probe := &batchedCorpusProbe{readErr: sentinel}
	clock := time.Unix(1_700_000_000, 0)
	err := scanCorpusSignalDocuments(
		t.Context(),
		probe,
		newCorpusSignalScanPacing(func() time.Time { return clock }),
		func(documentstore.Document) (bool, error) { return true, nil },
	)
	if !errors.Is(err, sentinel) || probe.legacyScans != 0 {
		t.Fatalf("batch read error = %v, legacy %d", err, probe.legacyScans)
	}
}

func TestCorpusSignalDocumentScanFallsBackToStoredDocuments(t *testing.T) {
	corpus := &countedCorpus{documents: corpusSignalDocuments()}
	pacing := newCorpusSignalScanPacing(time.Now)
	visited := 0
	err := scanCorpusSignalDocuments(
		t.Context(),
		corpus,
		pacing,
		func(documentstore.Document) (bool, error) {
			visited++

			return true, nil
		},
	)
	if err != nil || visited != len(corpus.documents) || corpus.scans.Load() != 1 {
		t.Fatalf("legacy scan = %v, %d, %d", err, visited, corpus.scans.Load())
	}
	sentinel := errors.New("legacy failure")
	corpus.err = sentinel
	if err := scanCorpusSignalDocuments(
		t.Context(),
		corpus,
		pacing,
		func(documentstore.Document) (bool, error) { return true, nil },
	); !errors.Is(err, sentinel) {
		t.Fatalf("legacy scan error = %v", err)
	}
}

var _ documentstore.StoredDocumentBatchReader = (*batchedCorpusProbe)(nil)

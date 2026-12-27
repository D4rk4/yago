package yagonode

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/hostrank"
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

type changingGenerationCorpus struct {
	generationCorpus
	change bool
}

func (c *changingGenerationCorpus) StoredDocuments(
	ctx context.Context,
	visit func(documentstore.Document) (bool, error),
) error {
	err := c.generationCorpus.StoredDocuments(ctx, visit)
	if c.change {
		c.generation++
		c.change = false
	}
	return err
}

func TestCorpusSignalRefreshPublishesWhenCorpusChangesDuringScan(t *testing.T) {
	corpus := &changingGenerationCorpus{
		generationCorpus: generationCorpus{
			countedCorpus: countedCorpus{documents: corpusSignalDocuments()},
			generation:    7,
		},
		change: true,
	}
	holder := hostrank.NewHolder()
	refresh := &corpusSignalRefresh{documents: corpus, hostRank: holder}
	refresh.scanAndPublish(t.Context())
	if holder.Current().Rank("target.example") != 1 || corpus.scans.Load() != 1 {
		t.Fatalf("changed scan authority = %#v, scans = %d", holder.Current(), corpus.scans.Load())
	}
	refresh.scanAndPublish(t.Context())
	refresh.scanAndPublish(t.Context())
	if corpus.scans.Load() != 2 {
		t.Fatalf("scans after change = %d, want 2", corpus.scans.Load())
	}
}

func TestCorpusSignalRefreshRetriesFailedCheckpointWithoutCorpusChange(t *testing.T) {
	corpus := &generationCorpus{
		countedCorpus: countedCorpus{documents: corpusSignalDocuments()},
		generation:    7,
	}
	repository := &memoryCorpusSignalCheckpoints{replaceError: errors.New("checkpoint unavailable")}
	holder := hostrank.NewHolder()
	refresh := &corpusSignalRefresh{documents: corpus, checkpoints: repository, hostRank: holder}

	refresh.scanAndPublish(t.Context())
	if holder.Current().Rank("target.example") != 1 {
		t.Fatalf("failed persistence did not publish authority: %#v", holder.Current())
	}
	if _, attempts, replacements := repository.snapshot(); attempts != 1 || replacements != 0 {
		t.Fatalf("failed persistence attempts = %d, replacements = %d", attempts, replacements)
	}
	repository.replaceError = nil
	refresh.scanAndPublish(t.Context())
	checkpoint, attempts, replacements := repository.snapshot()
	if attempts != 2 || replacements != 1 || corpus.scans.Load() != 2 ||
		!reflect.DeepEqual(checkpoint.Authority, holder.Current()) {
		t.Fatalf(
			"checkpoint retry attempts = %d, replacements = %d, scans = %d",
			attempts,
			replacements,
			corpus.scans.Load(),
		)
	}
	refresh.scanAndPublish(t.Context())
	if _, attempts, _ := repository.snapshot(); attempts != 2 || corpus.scans.Load() != 2 {
		t.Fatalf(
			"durable checkpoint repeated: attempts = %d, scans = %d",
			attempts,
			corpus.scans.Load(),
		)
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
	if got := corpus.scans.Load(); got != 1 {
		t.Fatalf("scans after a cancelled pass = %d, want 1", got)
	}
}

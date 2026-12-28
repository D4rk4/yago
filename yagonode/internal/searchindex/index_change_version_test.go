package searchindex

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/blevesearch/bleve/v2"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

type versionObservedShard struct {
	bleveIndexContract
	index   *BleveDiskIndex
	seen    uint64
	failure error
}

func (shard *versionObservedShard) Batch(batch *bleve.Batch) error {
	shard.seen = shard.index.ChangeVersion()
	if shard.failure != nil {
		return shard.failure
	}
	if err := shard.bleveIndexContract.Batch(batch); err != nil {
		return fmt.Errorf("write batch: %w", err)
	}
	return nil
}

func (shard *versionObservedShard) Delete(id string) error {
	shard.seen = shard.index.ChangeVersion()
	if shard.failure != nil {
		return shard.failure
	}
	if err := shard.bleveIndexContract.Delete(id); err != nil {
		return fmt.Errorf("delete document: %w", err)
	}
	return nil
}

func TestIndexChangeVersionBracketsWrites(t *testing.T) {
	for _, operation := range []string{"index", "batch", "delete", "upgrade"} {
		for _, fail := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/fail=%t", operation, fail), func(t *testing.T) {
				checkIndexChangeVersionBracketsWrite(t, operation, fail)
			})
		}
	}
}

func checkIndexChangeVersionBracketsWrite(t *testing.T, operation string, fail bool) {
	t.Helper()
	document := batchDoc("https://version-test.invalid/page", "amber lantern")
	var index *BleveDiskIndex
	if operation == "upgrade" {
		index = newFilterUpgradeFixture(t, []documentstore.Document{document})
	} else {
		index = newFilterDiskFixture(
			t,
			newFakeDocumentDirectory(document),
			[]documentstore.Document{document},
			1,
		)
	}
	shard := &versionObservedShard{bleveIndexContract: index.shards[0], index: index}
	failure := errors.New("synthetic write failure")
	if fail {
		shard.failure = failure
	}
	index.shards[0] = shard
	before := index.ChangeVersion()
	document.Title = "replacement"
	var err error
	switch operation {
	case "index":
		err = index.Index(t.Context(), document)
	case "batch":
		err = index.IndexBatch(t.Context(), []documentstore.Document{document})
	case "delete":
		err = index.Delete(t.Context(), documentID(document))
	case "upgrade":
		var stored bleveFilterUpgradeDocument
		stored, _, err = index.readBleveFilterUpgradeDocument(t.Context(), documentID(document))
		if err == nil {
			_, _, err = index.commitBleveFilterUpgrade(
				t.Context(),
				[]bleveFilterUpgradeDocument{stored},
			)
		}
	}
	if fail && !errors.Is(err, failure) || !fail && err != nil {
		t.Fatalf("failure=%t error=%v", fail, err)
	}
	if before%2 != 0 || shard.seen != before+1 || index.ChangeVersion() != before+2 {
		t.Fatalf("before=%d during=%d after=%d", before, shard.seen, index.ChangeVersion())
	}
}

func TestIndexChangeVersionKeepsUnchangedWrites(t *testing.T) {
	document := batchDoc("https://version-test.invalid/unchanged", "amber lantern")
	index := newFilterDiskFixture(
		t,
		newFakeDocumentDirectory(document),
		[]documentstore.Document{document},
		1,
	)
	before := index.ChangeVersion()
	if err := index.Index(t.Context(), document); err != nil {
		t.Fatal(err)
	}
	if err := index.IndexBatch(t.Context(), []documentstore.Document{document}); err != nil {
		t.Fatal(err)
	}
	stored, _, err := index.readBleveFilterUpgradeDocument(t.Context(), documentID(document))
	if err != nil {
		t.Fatal(err)
	}
	written, _, err := index.commitBleveFilterUpgrade(
		t.Context(),
		[]bleveFilterUpgradeDocument{stored},
	)
	if err != nil || written != 0 || index.ChangeVersion() != before {
		t.Fatalf(
			"unchanged written=%d before=%d after=%d error=%v",
			written,
			before,
			index.ChangeVersion(),
			err,
		)
	}
}

func TestTextConditionRowsRejectInProgressWrite(t *testing.T) {
	documents := make([]documentstore.Document, 300)
	for position := range documents {
		documents[position] = documentstore.Document{
			NormalizedURL: fmt.Sprintf("https://version-test.invalid/%04d", position),
			Title:         "amber lantern", Language: "en",
		}
	}
	index := newFilterDiskFixture(t, newFakeDocumentDirectory(documents...), documents, 1)
	request := filterRowProgressRequest(len(documents) + 1)
	control, err := index.Search(context.Background(), request)
	if err != nil || control.Partial || control.Total != len(documents) {
		t.Fatalf("control total=%d partial=%t error=%v", control.Total, control.Partial, err)
	}
	index.attemptedWrites.Add(1)
	result, err := index.Search(context.Background(), request)
	index.attemptedWrites.Add(1)
	if err != nil || len(result.Results) != len(documents) || !result.Partial ||
		!result.TotalLowerBound {
		t.Fatalf("rows=%d partial=%t lower=%t error=%v", len(result.Results), result.Partial,
			result.TotalLowerBound, err)
	}
}

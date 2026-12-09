package documentstore

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestStoredDocumentScanStopAcrossPartitions(t *testing.T) {
	directory, receiver, engine := openPagedDocuments(t)
	legacy := Document{NormalizedURL: "https://example.test/legacy"}
	raw, err := (documentCodec{}).Encode(legacy)
	if err != nil {
		t.Fatal(err)
	}
	engine.buckets[bucketName][legacy.NormalizedURL] = raw
	orderedURL := "https://example.test/ordered"
	receivePagedDocuments(t, receiver, orderedURL)
	documents := directory.(StoredDocuments)

	t.Run("stop", func(t *testing.T) {
		engine.pageReads.Store(0)
		var visited []string
		err := documents.StoredDocuments(t.Context(), func(doc Document) (bool, error) {
			visited = append(visited, doc.NormalizedURL)
			return false, nil
		})
		if err != nil || !slices.Equal(visited, []string{legacy.NormalizedURL}) ||
			engine.pageReads.Load() != 1 {
			t.Fatalf("stop = %v, visits = %v, pages = %d", err, visited, engine.pageReads.Load())
		}
	})

	t.Run("complete", func(t *testing.T) {
		engine.pageReads.Store(0)
		var visited []string
		err := documents.StoredDocuments(t.Context(), func(doc Document) (bool, error) {
			visited = append(visited, doc.NormalizedURL)
			return true, nil
		})
		if err != nil || !slices.Equal(visited, []string{legacy.NormalizedURL, orderedURL}) ||
			engine.pageReads.Load() != 2 {
			t.Fatalf(
				"complete = %v, visits = %v, pages = %d",
				err,
				visited,
				engine.pageReads.Load(),
			)
		}
	})

	t.Run("visitor error", func(t *testing.T) {
		engine.pageReads.Store(0)
		sentinel := errors.New("visitor failed")
		visits := 0
		err := documents.StoredDocuments(t.Context(), func(Document) (bool, error) {
			visits++
			return false, sentinel
		})
		if !errors.Is(err, sentinel) || visits != 1 || engine.pageReads.Load() != 1 {
			t.Fatalf(
				"visitor error = %v, visits = %d, pages = %d",
				err,
				visits,
				engine.pageReads.Load(),
			)
		}
	})

	t.Run("cancellation", func(t *testing.T) {
		engine.pageReads.Store(0)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		visits := 0
		err := documents.StoredDocuments(ctx, func(Document) (bool, error) {
			visits++
			cancel()
			return true, nil
		})
		if !errors.Is(err, context.Canceled) || visits != 1 || engine.pageReads.Load() != 1 {
			t.Fatalf(
				"cancellation = %v, visits = %d, pages = %d",
				err,
				visits,
				engine.pageReads.Load(),
			)
		}
	})
}

package documentstore

import (
	"context"
	"testing"
)

func TestStoredDocumentWriteGenerationAdvancesOnlyOnAdmittedWrites(t *testing.T) {
	t.Parallel()

	directory, receiver := openDocuments(t)
	generations, ok := directory.(StoredDocumentWriteGenerations)
	if !ok {
		t.Fatal("document directory does not report write generations")
	}
	documentURL := "https://example.org/generation"
	if generations.StoredDocumentWriteGeneration() != 0 {
		t.Fatalf("fresh generation = %d", generations.StoredDocumentWriteGeneration())
	}

	if _, err := receiver.Receive(t.Context(), []Document{{
		CanonicalURL:  documentURL,
		NormalizedURL: documentURL,
		Title:         "Generation",
		ExtractedText: "body text",
	}}); err != nil {
		t.Fatalf("receive: %v", err)
	}
	afterReceive := generations.StoredDocumentWriteGeneration()
	if afterReceive == 0 {
		t.Fatal("a stored document did not advance the write generation")
	}

	if _, _, err := directory.Document(t.Context(), documentURL); err != nil {
		t.Fatalf("document: %v", err)
	}
	if _, err := directory.(StoredDocumentBatchReader).ReadStoredDocumentBatch(
		t.Context(),
		"",
		MaximumStoredDocumentBatchSize,
	); err != nil {
		t.Fatalf("read batch: %v", err)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := directory.(DocumentEvictor).Delete(cancelled, documentURL); err == nil {
		t.Fatal("cancelled delete entered the write boundary")
	}
	if generations.StoredDocumentWriteGeneration() != afterReceive {
		t.Fatalf(
			"reads or a refused write changed the generation: %d -> %d",
			afterReceive,
			generations.StoredDocumentWriteGeneration(),
		)
	}

	if _, err := directory.(DocumentEvictor).Delete(t.Context(), documentURL); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if generations.StoredDocumentWriteGeneration() <= afterReceive {
		t.Fatal("a deleted document did not advance the write generation")
	}
}

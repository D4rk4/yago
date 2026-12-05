package searchindex

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func requireExistingBleveGenerationReopens(
	t *testing.T,
	path string,
	directory *fakeDocumentDirectory,
) {
	t.Helper()
	generation := []byte("bleve-v2.6.1-zapx-v17.2.3-v2\n")
	generationPath := bleveSegmentGenerationPath(path)
	if err := os.WriteFile(generationPath, generation, 0o600); err != nil {
		t.Fatalf("write existing generation: %v", err)
	}
	stored := &fakeStoredDocuments{err: errors.New("should not scan")}
	reopened, err := NewBleveDiskIndex(t.Context(), path, directory, stored)
	if err != nil {
		t.Fatalf("reopen disk index: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if stored.scans != 0 {
		t.Fatalf("reopen scanned documents: %d", stored.scans)
	}
	if marker, err := os.ReadFile(
		generationPath,
	); err != nil ||
		string(marker) != string(generation) {
		t.Fatalf("reopened generation = %q, error = %v", marker, err)
	}
	stats, err := reopened.Stats(t.Context())
	if err != nil {
		t.Fatalf("reopened Stats: %v", err)
	}
	if stats.Documents != 1 || stats.UpdatedAt.IsZero() {
		t.Fatalf("reopened stats = %#v", stats)
	}
}

func TestUnknownBleveGenerationRequiresRebuild(t *testing.T) {
	root := filepath.Join(t.TempDir(), "search.bleve")
	if err := os.WriteFile(root, []byte("index"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		bleveSegmentGenerationPath(root),
		[]byte("unknown\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}
	if err := requireCurrentBleveSegmentGeneration(root, false); err == nil {
		t.Fatal("unknown generation without a rebuild source was admitted")
	}
	if _, err := os.Stat(bleveRebuildStatePath(root)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused generation changed rebuild state: %v", err)
	}
	if err := requireCurrentBleveSegmentGeneration(root, true); err != nil {
		t.Fatalf("schedule rebuild: %v", err)
	}
	if state, err := os.ReadFile(
		bleveRebuildStatePath(root),
	); err != nil ||
		string(state) != "required\n" {
		t.Fatalf("rebuild state = %q, error = %v", state, err)
	}
}

package yagonode

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
)

type qualityIntakeStep struct {
	name       string
	query      string
	admitted   bool
	storedText string
	found      bool
	documents  int
}

func extractedQualityBatches(t *testing.T) []yagocrawlcontract.IngestBatch {
	t.Helper()
	fixturePath := filepath.Join(t.TempDir(), "batches.json")
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	command := exec.CommandContext(
		ctx,
		"go",
		"test",
		"./internal/pipeline",
		"-run",
		"^TestQualityIntakeCrawlerFixture$",
		"-count=1",
	)
	command.Dir = "../../../yago-crawler"
	command.Env = append(os.Environ(), "YAGO_TEST_QUALITY_FIXTURE="+fixturePath)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("crawler fixture: %v\n%s", err, output)
	}
	data, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatal(err)
	}
	var batches []yagocrawlcontract.IngestBatch
	if err := json.Unmarshal(data, &batches); err != nil {
		t.Fatal(err)
	}
	if len(batches) != 7 {
		t.Fatalf("extracted batches = %d, want 7", len(batches))
	}
	return batches
}

func TestHTMLQualityIntakeThroughDiskSearch(t *testing.T) {
	batches := extractedQualityBatches(t)
	node := openQualityIntakeNode(t)
	node.start(t, node.receiver)
	for position, step := range []qualityIntakeStep{
		{"first load", "valve", true, "valve", true, 1},
		{"same load", "valve", true, "valve", true, 1},
		{"useful replacement", "sensor", true, "sensor", true, 1},
		{"junk replacement", "sensor", false, "sensor", true, 1},
		{"first junk", "lorem", false, "", false, 1},
		{"junk to useful", "beacon", true, "beacon", true, 2},
		{"empty replacement", "sensor", false, "sensor", true, 2},
	} {
		t.Run(step.name, func(t *testing.T) {
			assertQualityIntakeStep(t, node, batches[position], step)
		})
	}
}

func assertQualityIntakeStep(
	t *testing.T,
	node *qualityIntakeNode,
	batch yagocrawlcontract.IngestBatch,
	step qualityIntakeStep,
) {
	t.Helper()
	if (batch.Document.ExtractedText == "") != (step.name == "empty replacement") {
		t.Fatalf("extracted text = %q", batch.Document.ExtractedText)
	}
	outcome := node.submit(t, batch)
	if (outcome == "admitted") != step.admitted {
		t.Fatalf("intake outcome = %q, admitted = %v", outcome, step.admitted)
	}
	document, stored, err := node.directory.Document(t.Context(), batch.Document.NormalizedURL)
	if err != nil || stored != (step.storedText != "") ||
		stored && !strings.Contains(document.ExtractedText, step.storedText) {
		t.Fatalf("stored = %v, text = %q, error = %v", stored, document.ExtractedText, err)
	}
	stats, err := node.index.Stats(t.Context())
	if err != nil || stats.Documents != step.documents {
		t.Fatalf("index documents = %d, error = %v, want %d", stats.Documents, err, step.documents)
	}
	results, err := node.index.Search(
		t.Context(),
		searchindex.SearchRequest{Query: step.query, MaxResults: 10},
	)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, result := range results.Results {
		found = found || result.URL == batch.Document.NormalizedURL
	}
	if found != step.found {
		t.Fatalf("search found = %v, want %v", found, step.found)
	}
	if step.name == "useful replacement" || step.name == "junk replacement" ||
		step.name == "empty replacement" {
		assertNoQualitySearchResults(t, node, "valve")
	}
	if step.name == "junk replacement" {
		assertNoQualitySearchResults(t, node, "lorem")
	}
	t.Logf("extracted=%t admitted=%t stored=%t indexed_documents=%d found=%t",
		batch.Document.ExtractedText != "", step.admitted, stored, stats.Documents, found)
}

func assertNoQualitySearchResults(t *testing.T, node *qualityIntakeNode, query string) {
	t.Helper()
	results, err := node.index.Search(
		t.Context(),
		searchindex.SearchRequest{Query: query, MaxResults: 10},
	)
	if err != nil || len(results.Results) != 0 {
		t.Fatalf("search %q results = %#v, error = %v", query, results.Results, err)
	}
}

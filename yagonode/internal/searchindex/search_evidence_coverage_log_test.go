package searchindex

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/tracectx"
)

type searchEvidenceCoverageCase struct {
	name        string
	candidates  int
	relaxed     bool
	text        string
	level       string
	inspected   int
	admitted    int
	uninspected int
}

func TestSearchEvidenceLogsCandidateCounts(t *testing.T) {
	for _, test := range []searchEvidenceCoverageCase{
		{
			name: "nothing admitted with one uninspected candidate", candidates: 51,
			relaxed: true, text: "unrelated", level: "WARN",
			inspected: 50, admitted: 0, uninspected: 1,
		},
		{
			name: "nothing admitted with all candidates inspected", candidates: 2,
			relaxed: true, text: "unrelated", level: "DEBUG",
			inspected: 2, admitted: 0, uninspected: 0,
		},
		{
			name: "all candidates inspected and admitted", candidates: 2,
			text: "needle", level: "DEBUG",
			inspected: 2, admitted: 2, uninspected: 0,
		},
		{
			name: "rows admitted with an uninspected tail", candidates: 32,
			text: "needle", level: "DEBUG",
			inspected: 30, admitted: 32, uninspected: 2,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			assertSearchEvidenceCoverageLog(t, test)
		})
	}
}

func assertSearchEvidenceCoverageLog(t *testing.T, test searchEvidenceCoverageCase) {
	t.Helper()
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(
		&output,
		&slog.HandlerOptions{Level: slog.LevelDebug},
	)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	ctx, _ := tracectx.StartServerSpan(t.Context(), "")
	serverSpanID, _ := tracectx.ServerSpanIDFromContext(ctx)
	candidates := make([]SearchResult, test.candidates)
	for index := range candidates {
		candidates[index] = SearchResult{DocumentID: fmt.Sprintf("doc-%02d", index)}
	}

	results, err := searchEvidenceResults(
		ctx,
		SearchRequest{Query: "needle", Terms: []string{"needle"}, Relaxed: test.relaxed},
		candidates,
		func(int) (documentstore.Document, bool, error) {
			return documentstore.Document{ExtractedText: test.text}, true, nil
		},
	)

	if test.relaxed {
		results = provenEvidence(results)
	}
	if err != nil || len(results) != test.admitted {
		t.Fatalf("results = %d, error = %v, want %d", len(results), err, test.admitted)
	}
	var event map[string]any
	if err := json.Unmarshal(output.Bytes(), &event); err != nil {
		t.Fatalf("decode one evidence line: %v from %q", err, output.String())
	}
	delete(event, "time")
	want := map[string]any{
		"level":        test.level,
		"msg":          "search evidence candidate counts",
		"candidates":   float64(test.candidates),
		"inspected":    float64(test.inspected),
		"admitted":     float64(test.admitted),
		"uninspected":  float64(test.uninspected),
		"serverSpanId": serverSpanID,
	}
	if fmt.Sprint(event) != fmt.Sprint(want) {
		t.Fatalf("evidence line = %v, want %v", event, want)
	}
}

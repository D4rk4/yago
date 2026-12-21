package snippetfetch

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/tracectx"
)

func captureDiscardLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{
		Level: slog.LevelDebug,
	})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	return &output
}

func searchWithDiscardLog(
	t *testing.T,
	ctx context.Context,
	results ...searchcore.Result,
) map[string]any {
	t.Helper()
	output := captureDiscardLog(t)
	search := WithSnippetEnrichment(innerSearcher{resp: searchcore.Response{
		TotalResults: len(results),
		Results:      results,
	}}, nil, testTextEvidence)
	if _, err := search.Search(ctx, searchcore.Request{
		Terms: []string{"query"}, Verify: searchcore.VerifyFalse,
	}); err != nil {
		t.Fatalf("search: %v", err)
	}
	logged := strings.TrimSpace(output.String())
	if logged == "" {
		return nil
	}
	var event map[string]any
	if err := json.Unmarshal([]byte(logged), &event); err != nil {
		t.Fatalf("decode discard log %q: %v", logged, err)
	}

	return event
}

func TestDiscardLogWarnsWhenEveryRemoteRowIsDiscarded(t *testing.T) {
	ctx, _ := tracectx.StartServerSpan(
		t.Context(),
		"00-11111111111111112222222222222222-3333333333333333-01",
	)
	spanID, _ := tracectx.ServerSpanIDFromContext(ctx)
	event := searchWithDiscardLog(t, ctx,
		searchcore.Result{Title: "local", Source: searchcore.SourceLocal},
		peerRow("https://peer.example/a", "unrelated"),
		peerRow("https://peer.example/b", "unrelated"),
	)
	if event["level"] != "WARN" || event["msg"] != remoteRowsDiscardedMessage ||
		event["remoteRows"] != float64(2) || event["discardedRows"] != float64(2) ||
		event["searchStopped"] != false || event["serverSpanId"] != spanID {
		t.Fatalf("event = %#v", event)
	}
}

func TestDiscardLogUsesDebugWhenSomeRemoteRowsRemain(t *testing.T) {
	event := searchWithDiscardLog(t, t.Context(),
		peerRow("https://peer.example/a", "query evidence"),
		peerRow("https://peer.example/b", "unrelated"),
	)
	if event["level"] != "DEBUG" || event["remoteRows"] != float64(2) ||
		event["discardedRows"] != float64(1) {
		t.Fatalf("event = %#v", event)
	}
}

func TestDiscardLogStaysSilentWhenNoRowIsDiscarded(t *testing.T) {
	if event := searchWithDiscardLog(t, t.Context(),
		peerRow("https://peer.example/a", "query evidence"),
	); event != nil {
		t.Fatalf("unexpected event = %#v", event)
	}
}

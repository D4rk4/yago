package websearch

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func captureAttributionLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	output := &bytes.Buffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(
		output,
		&slog.HandlerOptions{Level: slog.LevelDebug},
	)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	return output
}

func attributionRecords(t *testing.T, output *bytes.Buffer, message string) []map[string]any {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(output.Bytes()))
	var records []map[string]any
	for decoder.More() {
		var record map[string]any
		if err := decoder.Decode(&record); err != nil {
			t.Fatalf("decode log record: %v", err)
		}
		if record["msg"] == message {
			records = append(records, record)
		}
	}

	return records
}

func searchForSeeding(t *testing.T, provider Provider, request searchcore.Request) {
	t.Helper()
	searcher := NewFallbackSearcher(
		&stubSearcher{}, provider, enabled, WithSeeder(refusingSeeder{}))
	if _, err := searcher.Search(t.Context(), request); err != nil {
		t.Fatalf("search: %v", err)
	}
}

func TestSeedingRecordNamesEngineAndAcceptedRows(t *testing.T) {
	output := captureAttributionLog(t)
	provider := &stubProvider{results: []Result{
		{Title: "Needle", URL: "https://web.example/docs/needle", Engine: "synthetic-engine"},
		{Title: "Needle", URL: "https://web.example/needle", Engine: "synthetic-engine"},
	}}

	searchForSeeding(t, provider, searchcore.Request{
		Query: "needle", Terms: []string{"needle"}, InURL: "docs", Limit: 10,
	})

	records := attributionRecords(t, output, msgWebSeedConsidered)
	if len(records) != 1 || records[0]["level"] != "INFO" ||
		records[0]["engine"] != "synthetic-engine" || records[0]["accepted"] != float64(1) ||
		records[0]["results"] != float64(2) || records[0]["admitted"] != float64(0) {
		t.Fatalf("seeding records = %v", records)
	}
}

func TestSeedingRecordKeepsTheEngineOfCachedRows(t *testing.T) {
	output := captureAttributionLog(t)
	provider := NewDDGSProvider(DDGSConfig{
		Client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return htmlResponse(http.StatusOK, ""), nil
		})},
		CacheTTL: time.Minute,
	})
	provider.engines = []engine{tracingEngine("answering", Result{
		Title: "Needle", URL: "https://web.example/needle",
	})}
	request := searchcore.Request{Query: "needle", Terms: []string{"needle"}, Limit: 10}

	searchForSeeding(t, provider, request)
	searchForSeeding(t, provider, request)

	if attempts := attributionRecords(t, output, msgWebSearchEngineAttempt); len(attempts) != 1 {
		t.Fatalf("engine attempts = %v, want one fetch and one cached answer", attempts)
	}
	records := attributionRecords(t, output, msgWebSeedConsidered)
	if len(records) != 2 {
		t.Fatalf("seeding records = %v", records)
	}
	for _, record := range records {
		if record["engine"] != "answering" || record["accepted"] != float64(1) {
			t.Fatalf("seeding record = %v", record)
		}
	}
}

func TestEngineAttemptRecordsNameTheEngine(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		level  string
	}{
		{name: "successful attempt", status: http.StatusOK, level: "DEBUG"},
		{name: "failed attempt", status: http.StatusTooManyRequests, level: "WARN"},
	} {
		t.Run(test.name, func(t *testing.T) {
			output := captureAttributionLog(t)
			provider := circuitTestProvider(func(*http.Request) (*http.Response, error) {
				return htmlResponse(test.status, ""), nil
			})
			provider.engines = []engine{tracingEngine("answering", Result{
				Title: "Needle", URL: "https://web.example/needle",
			})}

			_, _ = provider.Search(t.Context(), "needle", 1)

			records := attributionRecords(t, output, msgWebSearchEngineAttempt)
			if len(records) != 1 || records[0]["level"] != test.level ||
				records[0]["engine"] != "answering" {
				t.Fatalf("engine records = %v", records)
			}
			fields := make([]string, 0, len(records[0]))
			for field := range records[0] {
				fields = append(fields, field)
			}
			slices.Sort(fields)
			want := []string{
				"accepted", "engine", "failure", "fetched", "level",
				"msg", "outcome", "rateLimited", "status", "time",
			}
			if !slices.Equal(fields, want) {
				t.Fatalf("engine record fields = %v, want %v", fields, want)
			}
		})
	}
}

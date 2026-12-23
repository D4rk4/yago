package tavilyapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/tracectx"
)

type searchTimingCase struct {
	name                       string
	body                       string
	response                   searchcore.Response
	err                        error
	intakeSlots                int
	instants                   []time.Duration
	status                     int
	beforePipelineMilliseconds float64
	pipelineMilliseconds       float64
	durationMilliseconds       float64
	logged                     bool
}

func TestSearchEndpointLogsTimingOfFailedSearches(t *testing.T) {
	lostSource := searchcore.Response{PartialFailures: []searchcore.PartialFailure{{
		Source: searchcore.PartialFailureSourceLocalSearch,
	}}}
	pipeline := []time.Duration{
		0, 40 * time.Millisecond, 340 * time.Millisecond, 345 * time.Millisecond,
	}
	for _, test := range []searchTimingCase{
		{
			name: "incomplete search", body: `{"query":"topic"}`, response: lostSource,
			intakeSlots: 1, instants: pipeline, status: http.StatusConflict,
			beforePipelineMilliseconds: 40, pipelineMilliseconds: 300, durationMilliseconds: 345, logged: true,
		},
		{
			name: "broken search", body: `{"query":"topic"}`, err: errors.New("broken"),
			intakeSlots: 1, instants: pipeline, status: http.StatusInternalServerError,
			beforePipelineMilliseconds: 40, pipelineMilliseconds: 300, durationMilliseconds: 345, logged: true,
		},
		{
			name: "refused before the pipeline", body: `{"query":"topic"}`,
			instants: []time.Duration{0, 7 * time.Millisecond},
			status:   http.StatusServiceUnavailable, beforePipelineMilliseconds: 7, durationMilliseconds: 7,
			logged: true,
		},
		{
			name: "successful search", body: `{"query":"topic"}`, intakeSlots: 1,
			instants: pipeline, status: http.StatusOK,
		},
		{
			name: "rejected request", body: `{`, intakeSlots: 1,
			instants: pipeline, status: http.StatusBadRequest,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			assertSearchTimingCase(t, test)
		})
	}
}

func assertSearchTimingCase(t *testing.T, test searchTimingCase) {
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
	instants := make([]time.Time, len(test.instants))
	for index, offset := range test.instants {
		instants[index] = time.Unix(1000, 0).Add(offset)
	}
	endpoint := searchEndpoint{
		search: &fakeSearcher{response: test.response, err: test.err},
		access: SearchAccessPolicy{BearerToken: searchTestKey},
		intake: newRequestAdmission(test.intakeSlots),
		now:    fixedClock(instants...),
	}
	req := httptest.NewRequestWithContext(
		ctx, http.MethodPost, PathSearch, strings.NewReader(test.body))
	req.Header.Set("Authorization", "Bearer "+searchTestKey)
	rec := httptest.NewRecorder()

	endpoint.ServeHTTP(rec, req)

	if rec.Code != test.status {
		t.Fatalf("status = %d, want %d", rec.Code, test.status)
	}
	if !test.logged {
		if output.Len() != 0 {
			t.Fatalf("unexpected log: %s", output.String())
		}

		return
	}
	var event map[string]any
	if err := json.Unmarshal(output.Bytes(), &event); err != nil {
		t.Fatalf("decode one timing line: %v from %q", err, output.String())
	}
	if event["msg"] != "failed search timing" || event["level"] != "WARN" ||
		event["status"] != float64(test.status) ||
		event["beforePipelineMilliseconds"] != test.beforePipelineMilliseconds ||
		event["pipelineMilliseconds"] != test.pipelineMilliseconds ||
		event["durationMilliseconds"] != test.durationMilliseconds ||
		event["serverSpanId"] != serverSpanID || len(event) != 8 {
		t.Fatalf("timing line = %v", event)
	}
}

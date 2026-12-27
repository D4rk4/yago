package yagonode

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/tavilyapi"
)

type firstSeenLivePeer struct {
	row searchcore.Result
}

func (s firstSeenLivePeer) Search(
	context.Context,
	searchcore.Request,
) (searchcore.Response, error) {
	return searchcore.Response{Results: []searchcore.Result{s.row}}, nil
}

func requestOriginSearch(
	t *testing.T,
	endpoint http.Handler,
	body string,
) tavilyapi.SearchResponse {
	t.Helper()
	request := httptest.NewRequestWithContext(
		t.Context(),
		http.MethodPost,
		tavilyapi.PathSearch,
		strings.NewReader(body),
	)
	request.Header.Set("Authorization", "Bearer origin-integration-key")
	recorder := httptest.NewRecorder()
	endpoint.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	var response tavilyapi.SearchResponse
	if err := json.NewDecoder(recorder.Body).Decode(&response); err != nil {
		t.Fatal(err)
	}
	return response
}

package yagonode

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/adminui"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
)

func TestIndexDocumentBrowseDisclosesEmptySampleBeforeLaterMatch(t *testing.T) {
	docs := make([]documentstore.Document, documentScanBudget+2)
	for i := range docs {
		docs[i] = documentstore.Document{
			CanonicalURL: fmt.Sprintf("https://other.example.test/%d", i),
		}
	}
	const matchURL = "https://target.example.test/match"
	docs[len(docs)-1] = documentstore.Document{CanonicalURL: matchURL}
	visits := 0
	source := newDocumentBrowseSource(fakeStoredDocuments{docs: docs, visits: &visits})
	page := source.BrowseDocuments(
		context.Background(),
		adminui.DocumentQuery{Domain: "target.example.test"},
	)
	if page.ScanFailed || !page.Sampled || len(page.Documents) != 0 ||
		visits != documentScanBudget+1 {
		t.Fatalf("sampled page = %+v, visits = %d", page, visits)
	}
	visits = 0
	console := adminui.New(adminui.Options{
		Index: newIndexSource(stubSearchIndex{
			stats: searchindex.IndexStats{Documents: len(docs), Backend: "test"},
		}),
		Documents: source,
	})
	response := httptest.NewRecorder()
	console.ServeHTTP(response, httptest.NewRequestWithContext(
		t.Context(),
		http.MethodGet,
		"/admin/index?domain=target.example.test",
		nil,
	))
	body := response.Body.String()
	if response.Code != http.StatusOK || visits != documentScanBudget+1 ||
		!strings.Contains(body, "No matching documents were found in the scanned sample.") ||
		!strings.Contains(body, "The scan stopped before all documents were examined.") ||
		strings.Contains(body, "No documents match.") || strings.Contains(body, matchURL) {
		t.Fatalf("sampled response = %d, visits = %d, body = %s", response.Code, visits, body)
	}
}

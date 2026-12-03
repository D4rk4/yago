package yagonode

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/adminui"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/memvault"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
)

func holdDocumentScan(
	t *testing.T,
	documents documentstore.StoredDocuments,
) (func(), <-chan struct{}) {
	t.Helper()
	scanEntered := make(chan struct{})
	releaseScan := make(chan struct{})
	scanDone := make(chan struct{})
	var scanErr error
	go func() {
		defer close(scanDone)
		scanErr = documents.StoredDocuments(
			t.Context(),
			func(documentstore.Document) (bool, error) {
				close(scanEntered)
				<-releaseScan
				return false, nil
			},
		)
	}()
	t.Cleanup(func() {
		select {
		case <-releaseScan:
		default:
			close(releaseScan)
		}
		select {
		case <-scanDone:
			if scanErr != nil {
				t.Errorf("held scan: %v", scanErr)
			}
		case <-time.After(5 * time.Second):
			t.Error("held scan did not finish after release")
		}
	})
	select {
	case <-scanEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("held scan did not start")
	}
	release := func() {
		close(releaseScan)
		select {
		case <-scanDone:
			if scanErr != nil {
				t.Fatalf("held scan: %v", scanErr)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("held scan did not finish after release")
		}
	}

	return release, scanDone
}

func TestIndexDocumentBrowseBoundsAdmissionWait(t *testing.T) {
	storage, err := memvault.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	directory, receiver, err := documentstore.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	const documentURL = "https://example.test/one"
	if _, err := receiver.Receive(t.Context(), []documentstore.Document{{
		NormalizedURL: documentURL,
		Title:         "One",
	}}); err != nil {
		t.Fatal(err)
	}
	documents := directory.(documentstore.StoredDocuments)
	releaseScan, scanDone := holdDocumentScan(t, documents)

	console := adminui.New(adminui.Options{
		Index: newIndexSource(stubSearchIndex{
			stats: searchindex.IndexStats{Documents: 1, Backend: "test"},
		}),
		Documents: newDocumentBrowseSource(documents),
	})
	t.Run("browser budget", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		response := httptest.NewRecorder()
		done := make(chan struct{})
		started := time.Now()
		go func() {
			console.ServeHTTP(
				response,
				httptest.NewRequestWithContext(ctx, http.MethodGet, "/admin/index", nil),
			)
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			cancel()
			<-done
			t.Fatal("Index waited for the held scan beyond its browser budget")
		}
		if time.Since(started) < 500*time.Millisecond {
			t.Fatal("Index did not wait for the configured browser budget")
		}
		if response.Code != http.StatusOK ||
			!strings.Contains(response.Body.String(), "Document browser is unavailable.") ||
			strings.Contains(response.Body.String(), "No documents match.") {
			t.Fatalf("blocked Index response = %d, %s", response.Code, response.Body.String())
		}
		select {
		case <-scanDone:
			t.Fatal("held scan finished before release")
		default:
		}
	})

	t.Run("parent deadline", func(t *testing.T) {
		testDocumentBrowseParentDeadline(t, documents)
	})
	t.Run("parent cancellation", func(t *testing.T) {
		testDocumentBrowseParentCancellation(t, documents)
	})

	releaseScan()
	response := httptest.NewRecorder()
	console.ServeHTTP(
		response,
		httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/admin/index", nil),
	)
	if response.Code != http.StatusOK ||
		!strings.Contains(response.Body.String(), documentURL) ||
		strings.Contains(response.Body.String(), "Document browser is unavailable.") {
		t.Fatalf("healthy Index response = %d, %s", response.Code, response.Body.String())
	}
}

func testDocumentBrowseParentDeadline(t *testing.T, documents documentstore.StoredDocuments) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	page := newDocumentBrowseSource(documents).BrowseDocuments(ctx, adminui.DocumentQuery{})
	if !page.ScanFailed || len(page.Documents) != 0 ||
		time.Since(started) > 900*time.Millisecond {
		t.Fatalf("deadline browse = %+v after %s", page, time.Since(started))
	}
}

func testDocumentBrowseParentCancellation(t *testing.T, documents documentstore.StoredDocuments) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	page := newDocumentBrowseSource(documents).BrowseDocuments(ctx, adminui.DocumentQuery{})
	if !page.ScanFailed || len(page.Documents) != 0 {
		t.Fatalf("cancelled browse = %+v", page)
	}
}

type pauseAfterFirstStoredDocument struct {
	stored documentstore.StoredDocuments
}

func (s pauseAfterFirstStoredDocument) StoredDocuments(
	ctx context.Context,
	visit func(documentstore.Document) (bool, error),
) error {
	err := s.stored.StoredDocuments(ctx, func(doc documentstore.Document) (bool, error) {
		keep, err := visit(doc)
		if err != nil || !keep {
			return keep, err
		}
		<-ctx.Done()

		return keep, nil
	})
	if err != nil {
		return fmt.Errorf("scan stored documents: %w", err)
	}

	return nil
}

func TestIndexDocumentBrowseReturnsPartialScanOnTimeout(t *testing.T) {
	storage, err := memvault.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	directory, receiver, err := documentstore.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	const firstURL = "https://example.test/first"
	const secondURL = "https://example.test/second"
	if _, err := receiver.Receive(t.Context(), []documentstore.Document{
		{NormalizedURL: firstURL},
		{NormalizedURL: secondURL},
	}); err != nil {
		t.Fatal(err)
	}
	documents := directory.(documentstore.StoredDocuments)
	console := adminui.New(adminui.Options{
		Index: newIndexSource(stubSearchIndex{
			stats: searchindex.IndexStats{Documents: 2, Backend: "test"},
		}),
		Documents: newDocumentBrowseSource(pauseAfterFirstStoredDocument{stored: documents}),
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	response := httptest.NewRecorder()
	console.ServeHTTP(
		response,
		httptest.NewRequestWithContext(ctx, http.MethodGet, "/admin/index", nil),
	)
	if ctx.Err() != nil || response.Code != http.StatusOK ||
		!strings.Contains(response.Body.String(), "Document browser is unavailable.") ||
		!strings.Contains(response.Body.String(), "this is a partial list.") ||
		!strings.Contains(response.Body.String(), firstURL) ||
		strings.Contains(response.Body.String(), secondURL) ||
		strings.Contains(response.Body.String(), "No documents match.") {
		t.Fatalf(
			"partial Index response = %d, parent error = %v, %s",
			response.Code,
			ctx.Err(),
			response.Body.String(),
		)
	}
	page := newDocumentBrowseSource(documents).BrowseDocuments(t.Context(), adminui.DocumentQuery{})
	if page.ScanFailed || page.Matched != 2 || len(page.Documents) != 2 {
		t.Fatalf("browse after partial scan = %+v", page)
	}
}

func TestIndexDocumentBrowseRendersGenuineEmptyStore(t *testing.T) {
	storage, err := memvault.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	directory, _, err := documentstore.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	console := adminui.New(adminui.Options{
		Index:     newIndexSource(stubSearchIndex{stats: searchindex.IndexStats{Backend: "test"}}),
		Documents: newDocumentBrowseSource(directory.(documentstore.StoredDocuments)),
	})
	response := httptest.NewRecorder()
	console.ServeHTTP(
		response,
		httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/admin/index", nil),
	)
	if response.Code != http.StatusOK ||
		!strings.Contains(response.Body.String(), "No documents match.") ||
		strings.Contains(response.Body.String(), "Document browser is unavailable.") {
		t.Fatalf("empty Index response = %d, %s", response.Code, response.Body.String())
	}
}

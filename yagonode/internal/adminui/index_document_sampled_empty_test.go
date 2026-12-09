package adminui

import (
	"net/http"
	"strings"
	"testing"
)

func TestConsoleIndexDocumentBrowserSampleStates(t *testing.T) {
	t.Parallel()
	const sampledEmpty = "No matching documents were found in the scanned sample. " +
		"The scan stopped before all documents were examined."
	const completeEmpty = "No documents match."
	const unavailable = "Document browser is unavailable."
	tests := []struct {
		name   string
		page   DocumentPage
		want   []string
		absent []string
	}{
		{
			name:   "sampled empty",
			page:   DocumentPage{Sampled: true},
			want:   []string{`role="status">` + sampledEmpty},
			absent: []string{completeEmpty, unavailable},
		},
		{
			name:   "completed empty",
			want:   []string{`role="status">` + completeEmpty},
			absent: []string{sampledEmpty, unavailable},
		},
		{
			name:   "sampled empty failure",
			page:   DocumentPage{Sampled: true, ScanFailed: true},
			want:   []string{unavailable},
			absent: []string{sampledEmpty, completeEmpty},
		},
		{
			name: "sampled partial failure",
			page: DocumentPage{
				Documents:  []DocumentSummary{{URL: "https://example.test/partial"}},
				Matched:    1,
				Sampled:    true,
				ScanFailed: true,
			},
			want: []string{
				unavailable,
				"this is a partial list.",
				"https://example.test/partial",
			},
			absent: []string{sampledEmpty, completeEmpty, "the scan stops early"},
		},
		{
			name: "sampled nonempty",
			page: DocumentPage{
				Documents: []DocumentSummary{{URL: "https://example.test/sample"}},
				Matched:   1,
				Sampled:   true,
			},
			want: []string{
				"https://example.test/sample",
				"the scan stops early",
			},
			absent: []string{sampledEmpty, completeEmpty, unavailable},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			console := New(Options{
				Index:     fakeIndex{snap: IndexStats{Available: true}},
				Documents: &fakeDocuments{page: test.page},
			})
			got := do(t, console, "/admin/index")
			if got.status != http.StatusOK {
				t.Fatalf("status = %d", got.status)
			}
			for _, want := range test.want {
				if !strings.Contains(got.body, want) {
					t.Errorf("document browser missing %q", want)
				}
			}
			for _, absent := range test.absent {
				if strings.Contains(got.body, absent) {
					t.Errorf("document browser unexpectedly contains %q", absent)
				}
			}
		})
	}
}

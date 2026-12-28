package documentstore

import (
	"slices"
	"testing"
)

func TestDocumentTextFieldsKeepEachTextApart(t *testing.T) {
	got := DocumentTextFields(Document{
		Title: "title", ExtractedText: "body", Headings: []string{"first", "second"},
		Inlinks: []AnchorText{{Text: "anchor", URL: "https://example.test/source"}},
	})
	if want := []string{"title", "body", "first", "second", "anchor"}; !slices.Equal(got, want) {
		t.Fatalf("fields = %q, want %q", got, want)
	}
}

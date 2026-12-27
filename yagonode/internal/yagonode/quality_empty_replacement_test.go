package yagonode

import (
	"reflect"
	"testing"

	"github.com/D4rk4/yago/yagocrawlcontract"
)

func TestMetadataOnlyPagePreservesStoredText(t *testing.T) {
	node := openQualityIntakeNode(t)
	node.start(t, node.receiver)
	for _, tc := range []struct {
		name     string
		document yagocrawlcontract.DocumentIngest
		want     string
	}{
		{"title", yagocrawlcontract.DocumentIngest{Title: "Harbor title"}, "admitted"},
		{"heading", yagocrawlcontract.DocumentIngest{Headings: []string{"Pier heading"}}, "admitted"},
		{"image", yagocrawlcontract.DocumentIngest{Images: []yagocrawlcontract.ImageMetadata{{URL: "https://example.org/image.png", AltText: "Beacon"}}}, "admitted"},
		{"empty", yagocrawlcontract.DocumentIngest{}, "empty"},
	} {
		batch := qualityPage("https://example.org/"+tc.name, "", "")
		batch.Document.Title = tc.document.Title
		batch.Document.Headings = tc.document.Headings
		batch.Document.Images = tc.document.Images
		if got := node.submit(t, batch); got != tc.want {
			t.Fatalf("%s outcome = %q, want %q", tc.name, got, tc.want)
		}
		_, found, err := node.directory.Document(t.Context(), batch.SourceURL)
		if err != nil || found != (tc.want == "admitted") {
			t.Fatalf("%s stored = %t, error = %v", tc.name, found, err)
		}
	}
	full := qualityPage(
		"https://example.org/full",
		"Original title",
		"The sensor records the pressure.",
	)
	if got := node.submit(t, full); got != "admitted" {
		t.Fatalf("full page outcome = %q", got)
	}
	empty := qualityPage(full.SourceURL, "Replacement title", "")
	if got := node.submit(t, empty); got != "empty" {
		t.Fatalf("empty replacement outcome = %q", got)
	}
	stored, found, err := node.directory.Document(t.Context(), full.SourceURL)
	if err != nil || !found || stored.ExtractedText != full.Document.ExtractedText ||
		stored.Title != full.Document.Title {
		t.Fatalf("full page after refusal = %#v, found = %t, error = %v", stored, found, err)
	}
	metadata := qualityPage("https://example.org/title", "Updated title", "")
	if got := node.submit(t, metadata); got != "admitted" {
		t.Fatalf("metadata replacement outcome = %q", got)
	}
	stored, found, err = node.directory.Document(t.Context(), metadata.SourceURL)
	if err != nil || !found || stored.Title != metadata.Document.Title ||
		stored.ExtractedText != "" {
		t.Fatalf("metadata replacement = %#v, found = %t, error = %v", stored, found, err)
	}
	if !reflect.DeepEqual(node.observer.refusals, []string{"empty", "empty"}) {
		t.Fatalf("refusal causes = %v", node.observer.refusals)
	}
}

package yagonode

import (
	"reflect"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func TestDocumentAuthorityLinkLimit(t *testing.T) {
	for _, links := range [][]string{
		{"https://a.test/", "https://b.test/", "https://c.test/"},
		{"https://c.test/", "https://b.test/", "https://a.test/"},
	} {
		document := documentstore.Document{
			NormalizedURL: "https://source.example/",
			Outlinks:      links,
		}
		selected, dropped := selectDocumentAuthorityCitations(document, 3)
		if len(selected) != 3 || dropped != 0 {
			t.Fatalf("admitted links = %#v, dropped = %d", selected, dropped)
		}
		selected, dropped = selectDocumentAuthorityCitations(document, 2)
		if len(selected) != 2 || selected[0].TargetURL != "https://a.test/" ||
			selected[1].TargetURL != "https://b.test/" ||
			dropped != 1 {
			t.Fatalf("limited links = %#v, dropped = %d", selected, dropped)
		}
		if !reflect.DeepEqual(links, document.Outlinks) {
			t.Fatal("selection changed document links")
		}
	}
}

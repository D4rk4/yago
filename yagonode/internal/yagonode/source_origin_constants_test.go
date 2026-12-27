package yagonode

import (
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func TestDocumentAndSearchOriginValuesAgree(t *testing.T) {
	for _, tc := range []struct {
		name, document, search string
	}{
		{"page", documentstore.ContentOriginPage, searchcore.ContentOriginPage},
		{"peer", documentstore.ContentOriginPeer, searchcore.ContentOriginPeer},
	} {
		if tc.document != tc.search {
			t.Errorf("%s origin differs: document %q, search %q", tc.name, tc.document, tc.search)
		}
	}
}

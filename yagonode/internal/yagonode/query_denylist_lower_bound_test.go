package yagonode

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
	"github.com/D4rk4/yago/yagonode/internal/searchlocal"
	"github.com/D4rk4/yago/yagonode/internal/searchsession"
	"github.com/D4rk4/yago/yagonode/internal/urldenylist"
)

type lowerBoundDocuments map[string]documentstore.Document

func (docs lowerBoundDocuments) Document(
	_ context.Context,
	id string,
) (documentstore.Document, bool, error) {
	doc, found := docs[id]
	return doc, found, nil
}

func (docs lowerBoundDocuments) Count(context.Context) (int, error) {
	return len(docs), nil
}

func TestDenylistKeepsOpenZeroForTextCondition(t *testing.T) {
	documents := lowerBoundDocuments{}
	for index := range 300 {
		doc := documentstore.Document{
			NormalizedURL: fmt.Sprintf("https://blocked.example/%03d", index),
			Title:         "amber lantern",
			ExtractedText: "amber lantern",
		}
		documents[doc.NormalizedURL] = doc
	}
	index, err := searchindex.NewBleveDiskIndex(
		t.Context(),
		filepath.Join(t.TempDir(), "index"),
		documents,
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	for _, doc := range documents {
		if err := index.Index(t.Context(), doc); err != nil {
			t.Fatal(err)
		}
	}
	request := searchcore.RequestWithParsedQuery(
		searchcore.Request{Query: `"amber lantern"`, Source: searchcore.SourceLocal, Limit: 1},
	)
	local := searchlocal.NewSearcher(index)
	deny := openDenylistStore(
		t,
		map[urldenylist.Kind][]string{urldenylist.KindDomain: {"blocked.example"}},
	)
	filtered := withDenylistFilter(local, deny)
	page, err := searchsession.NewStableWindow(searchcore.NewLexicalRerankSearcher(filtered)).
		Search(t.Context(), request)
	if err != nil || len(page.Results) != 0 || page.TotalResults != 0 ||
		!page.Availability.TotalLowerBound ||
		!page.UnprovenZero() {
		t.Fatalf("denied page = %#v, error = %v", page, err)
	}
	allowed, err := local.Search(t.Context(), request)
	if err != nil || len(allowed.Results) != 1 || allowed.TotalResults != 1 ||
		!allowed.Availability.TotalLowerBound {
		t.Fatalf("allowed page = %#v, error = %v", allowed, err)
	}
}

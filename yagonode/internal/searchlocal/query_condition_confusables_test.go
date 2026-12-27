package searchlocal

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
)

type conditionConfusableDocuments map[string]documentstore.Document

func (docs conditionConfusableDocuments) Document(
	_ context.Context, id string,
) (documentstore.Document, bool, error) {
	doc, found := docs[id]
	return doc, found, nil
}

func (docs conditionConfusableDocuments) Count(context.Context) (int, error) {
	return len(docs), nil
}

func TestLocalQueryConditionsRejectConfusableRows(t *testing.T) {
	for _, test := range []struct {
		name   string
		query  string
		admit  string
		refuse []string
	}{
		{"repeated phrase", `"new new york"`, "new new york", []string{"new york"}},
		{"dotted version", "1.2.3", "1.2.3", []string{"1 2 3", "1.2.4"}},
		{"decimal", "10.5", "10.5", []string{"10 5"}},
		{"slash joined", "A/B testing", "A/B testing", []string{"A with B testing"}},
		{"ampersand joined", "R&D", "R&D", []string{"R with D"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			documents := make(conditionConfusableDocuments)
			for i, text := range append([]string{test.admit}, test.refuse...) {
				url := "https://example.test/" + string(rune('a'+i)) + "/1.2.3/10.5"
				documents[url] = documentstore.Document{
					NormalizedURL: url,
					Title:         text,
					ExtractedText: text,
				}
			}
			for _, backend := range []string{"memory", "disk"} {
				t.Run(backend, func(t *testing.T) {
					index := conditionConfusableIndex(t, backend, documents)
					assertConditionConfusableResults(t, index, test.query)
				})
			}
		})
	}
}

func conditionConfusableIndex(
	t *testing.T, backend string, documents conditionConfusableDocuments,
) searchindex.SearchIndex {
	t.Helper()
	var index searchindex.SearchIndex
	var closeIndex func() error
	if backend == "memory" {
		memory, err := searchindex.NewBleveMemoryIndex(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		index, closeIndex = memory, memory.Close
	} else {
		disk, err := searchindex.NewBleveDiskIndex(
			t.Context(), filepath.Join(t.TempDir(), "search.bleve"), documents, nil,
		)
		if err != nil {
			t.Fatal(err)
		}
		index, closeIndex = disk, disk.Close
	}
	t.Cleanup(func() { _ = closeIndex() })
	for _, document := range documents {
		if err := index.Index(t.Context(), document); err != nil {
			t.Fatal(err)
		}
	}
	return index
}

func assertConditionConfusableResults(t *testing.T, index searchindex.SearchIndex, query string) {
	t.Helper()
	request, err := searchcore.ParsePublicRequest(searchcore.Request{Query: query, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	response, err := NewSearcher(index).Search(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	urls := make([]string, len(response.Results))
	for i, result := range response.Results {
		urls[i] = result.URL
	}
	if !slices.Equal(urls, []string{"https://example.test/a/1.2.3/10.5"}) {
		t.Errorf("results = %q, want the admitted row only", urls)
	}
}

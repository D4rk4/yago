package yagonode

import (
	"fmt"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/hostrank"
)

func TestCorpusSignalRefreshIncludesAllIndependentDomainEdges(t *testing.T) {
	const edges = 5_000
	documents := make([]documentstore.Document, edges)
	for index := range documents {
		documents[index] = documentstore.Document{
			NormalizedURL: fmt.Sprintf("https://source-%05d.example/page", index),
			Outlinks:      []string{fmt.Sprintf("https://target-%05d.test/", index)},
		}
	}
	holder := hostrank.NewHolder()
	refresh := &corpusSignalRefresh{
		documents: &countedCorpus{documents: documents},
		hostRank:  holder,
	}
	refresh.scanAndPublish(t.Context())
	table := holder.Current()
	if table.Len() != edges*2 {
		t.Fatalf("authority domains = %d, want %d", table.Len(), edges*2)
	}
	for index := range edges {
		domain := fmt.Sprintf("target-%05d.test", index)
		if table.Confidence(domain) <= 0 {
			t.Fatalf("missing authority evidence for %q", domain)
		}
	}
}

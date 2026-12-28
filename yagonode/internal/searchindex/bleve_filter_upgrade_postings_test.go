package searchindex

import (
	"reflect"
	"sort"
	"testing"

	"github.com/blevesearch/bleve/v2"
	bleveindex "github.com/blevesearch/bleve_index_api"
)

type filterUpgradePosting struct {
	id        string
	frequency uint64
	norm      float64
}

func filterUpgradePostings(
	t *testing.T,
	index bleve.Index,
) map[string]map[string][]filterUpgradePosting {
	t.Helper()
	reader := bleveTermPostingsShardSnapshot(t, index)
	fields, err := reader.Fields()
	if err != nil {
		t.Fatal(err)
	}
	result := make(map[string]map[string][]filterUpgradePosting)
	for _, field := range fields {
		postings := filterUpgradeFieldPostings(t, reader, field)
		if len(postings) > 0 {
			result[field] = postings
		}
	}
	return result
}

func filterUpgradeFieldPostings(
	t *testing.T, reader bleveindex.IndexReader, field string,
) map[string][]filterUpgradePosting {
	t.Helper()
	dictionary, err := reader.FieldDict(field)
	if err != nil {
		t.Fatal(err)
	}
	result := make(map[string][]filterUpgradePosting)
	for {
		entry, err := dictionary.Next()
		if err != nil {
			t.Fatal(err)
		}
		if entry == nil {
			break
		}
		postings := filterUpgradeTermPostings(t, reader, field, entry.Term)
		if len(postings) > 0 {
			result[entry.Term] = postings
		}
	}
	if err := dictionary.Close(); err != nil {
		t.Fatal(err)
	}
	return result
}

func filterUpgradeTermPostings(
	t *testing.T, reader bleveindex.IndexReader, field, value string,
) []filterUpgradePosting {
	t.Helper()
	terms, err := reader.TermFieldReader(t.Context(), []byte(value), field, true, true, false)
	if err != nil {
		t.Fatal(err)
	}
	var postings []filterUpgradePosting
	for {
		term, err := terms.Next(nil)
		if err != nil {
			t.Fatal(err)
		}
		if term == nil {
			break
		}
		id, err := reader.ExternalID(term.ID)
		if err != nil {
			t.Fatal(err)
		}
		postings = append(postings, filterUpgradePosting{id, term.Freq, term.Norm})
	}
	if err := terms.Close(); err != nil {
		t.Fatal(err)
	}
	sort.Slice(postings, func(i, j int) bool { return postings[i].id < postings[j].id })
	return postings
}

func filterUpgradeStoredFields(t *testing.T, index bleve.Index, id string) map[string][]string {
	t.Helper()
	document, err := index.Document(id)
	if err != nil || document == nil {
		t.Fatalf("document %q = %v, %v", id, document, err)
	}
	fields := make(map[string][]string)
	document.VisitFields(func(field bleveindex.Field) {
		fields[field.Name()] = append(fields[field.Name()], string(field.Value()))
	})
	return fields
}

func assertFilterUpgradeMatchesRebuild(
	t *testing.T,
	upgraded, rebuilt *BleveDiskIndex,
	ids []string,
) {
	t.Helper()
	for number := range upgraded.shards {
		got := filterUpgradePostings(t, upgraded.shards[number])
		want := filterUpgradePostings(t, rebuilt.shards[number])
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("shard %d postings differ: upgraded=%v rebuilt=%v", number, got, want)
		}
	}
	for _, id := range ids {
		got := filterUpgradeStoredFields(t, diskShard(upgraded.shards, id), id)
		want := filterUpgradeStoredFields(t, diskShard(rebuilt.shards, id), id)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("document %q stored fields differ: upgraded=%v rebuilt=%v", id, got, want)
		}
	}
}

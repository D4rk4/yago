package searchremote

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagoproto"
)

func TestPeerAuthorExclusion(t *testing.T) {
	request := searchcore.RequestWithParsedQuery(searchcore.Request{Query: "amber lantern -author:Ada"})
	for _, test := range []struct {
		author string
		keep   bool
	}{
		{"Ada Finch", false},
		{"Bea Reed", true},
		{"", true},
	} {
		row := metadataRow(t, hashFor("author"), "https://example.test/guide", "amber lantern")
		if test.author != "" {
			row.Properties[yagomodel.URLMetaAuthor] = yagomodel.EncodeBase64WireForm(test.author)
		}
		result, err := searchResult(t.Context(), row)
		if err != nil {
			t.Fatal(err)
		}
		if result.Author != test.author {
			t.Errorf("author = %q, want %q", result.Author, test.author)
		}
		if got := searchcore.ResultSatisfiesDomainConstraints(request, result); got != test.keep {
			t.Errorf("author %q kept = %t, want %t", test.author, got, test.keep)
		}
	}
}

func TestPeerPositiveAuthorRetainsReceivedRows(t *testing.T) {
	request := searchcore.Request{Query: "amber", Terms: []string{"amber"}, Author: "Ada", Limit: 10}
	wire := remoteSearchRequest(request, "freeworld", time.Second)
	if got := wire.Form().Get(yagoproto.FieldAuthor); got != "Ada" {
		t.Fatalf("peer author = %q, want Ada", got)
	}
	rows := []yagomodel.URIMetadataRow{
		metadataRow(t, hashFor("positive-one"), "https://example.test/one", "amber one"),
		metadataRow(t, hashFor("positive-two"), "https://example.test/two", "amber two"),
	}
	rows[0].Properties[yagomodel.URLMetaAuthor] = yagomodel.EncodeBase64WireForm("Ada Finch")
	rows[1].Properties[yagomodel.URLMetaAuthor] = yagomodel.EncodeBase64WireForm("Bea Reed")
	results, err := searchResultsWithinBudget(t.Context(), request, rows, newRemoteScorer(request.Terms, weightsOrDefault(nil)()), newRemoteQueryBudget())
	if err != nil || len(results) != 2 {
		t.Fatalf("positive author rows = %d, err = %v", len(results), err)
	}
	for _, result := range results {
		if !searchcore.ResultSatisfiesDomainConstraints(request, result) {
			t.Errorf("positive author rejected peer result %q", result.URL)
		}
	}
}

func TestPeerAuthorUsesDecodedMetadataBudget(t *testing.T) {
	row := metadataRow(t, hashFor("author-budget"), "a", "b")
	row.Properties[yagomodel.URLMetaAuthor] = yagomodel.EncodeCompactWireForm(strings.Repeat("a", 2048))
	result, err := searchResult(t.Context(), row)
	if err != nil || len(result.Author) != 2048 {
		t.Fatalf("bounded author length = %d, err = %v", len(result.Author), err)
	}
	row.Properties[yagomodel.URLMetaAuthor] = yagomodel.EncodeCompactWireForm(strings.Repeat("a", 2049))
	if _, err := searchResult(t.Context(), row); err == nil {
		t.Fatal("oversized author was accepted")
	}
	row.Properties[yagomodel.URLMetaAuthor] = yagomodel.EncodeBase64WireForm("cd")
	budget := newRemoteQueryBudget()
	budget.decodedBytesRemaining = 3
	if _, err := searchResultWithinBudget(t.Context(), searchcore.Request{}, row, budget); !errors.Is(err, errRemoteSearchDecodedBudgetExhausted) {
		t.Fatalf("author aggregate budget error = %v", err)
	}
}

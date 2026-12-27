package searchremote

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagoproto"
)

func TestPeerAuthorExclusion(t *testing.T) {
	request := searchcore.RequestWithParsedQuery(
		searchcore.Request{Query: "amber lantern -author:Ada"},
	)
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
	request := searchcore.Request{
		Query:  "amber",
		Terms:  []string{"amber"},
		Author: "Ada",
		Limit:  10,
	}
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
	results, err := searchResultsWithinBudget(
		t.Context(),
		request,
		rows,
		newRemoteScorer(request.Terms, weightsOrDefault(nil)()),
		newRemoteQueryBudget(),
	)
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
	row.Properties[yagomodel.URLMetaAuthor] = yagomodel.EncodeCompactWireForm(
		strings.Repeat("a", 2048),
	)
	result, err := searchResult(t.Context(), row)
	if err != nil || len(result.Author) != 2048 {
		t.Fatalf("bounded author length = %d, err = %v", len(result.Author), err)
	}
	budget := newRemoteQueryBudget()
	if budget.decodedAuthorBytesRemaining != remoteQueryDecodedByteBudget/4 {
		t.Fatalf("author allowance = %d", budget.decodedAuthorBytesRemaining)
	}
	budget.decodedBytesRemaining = 2
	budget.decodedAuthorBytesRemaining = 2048
	result, err = searchResultWithinBudget(t.Context(), row, budget)
	if err != nil || len(result.Author) != 2048 || budget.decodedBytesRemaining != 0 ||
		budget.decodedAuthorBytesRemaining != 0 {
		t.Fatalf(
			"author length = %d, metadata remaining = %d, author remaining = %d, err = %v",
			len(result.Author),
			budget.decodedBytesRemaining,
			budget.decodedAuthorBytesRemaining,
			err,
		)
	}
	row.Properties[yagomodel.URLMetaAuthor] = yagomodel.EncodeCompactWireForm(
		strings.Repeat("a", 2049),
	)
	result, err = searchResult(t.Context(), row)
	if err != nil || result.Author != "" {
		t.Fatalf("oversized author = %q, err = %v", result.Author, err)
	}
	row.Properties[yagomodel.URLMetaAuthor] = yagomodel.EncodeBase64WireForm("cd")
	budget = newRemoteQueryBudget()
	budget.decodedBytesRemaining = 2
	budget.decodedAuthorBytesRemaining = 1
	result, err = searchResultWithinBudget(t.Context(), row, budget)
	if err != nil || result.Author != "" || budget.decodedBytesRemaining != 0 ||
		budget.decodedAuthorBytesRemaining != 1 {
		t.Fatalf(
			"author = %q, metadata remaining = %d, author remaining = %d, err = %v",
			result.Author,
			budget.decodedBytesRemaining,
			budget.decodedAuthorBytesRemaining,
			err,
		)
	}
}

func TestMorphologyPassesPreserveTitlesAfterLargeAuthors(t *testing.T) {
	rows := peerAuthorRows(t)[:2]
	rows[0].Properties[yagomodel.URLMetaAuthor] = yagomodel.EncodeCompactWireForm(
		strings.Repeat("a", remoteMetadataAuthorByteLimit),
	)
	rows[1].Properties[yagomodel.URLMetaColDescription] = yagomodel.EncodeCompactWireForm(
		strings.Repeat("b", remoteMetadataTitleByteLimit),
	)
	rows[1].Properties[yagomodel.URLMetaAuthor] = yagomodel.EncodeBase64WireForm("Bea")
	var calls atomic.Int32
	config := onePeerConfig(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		index := int(calls.Add(1)) - 1
		if index >= len(rows) {
			t.Errorf("unexpected peer call %d", index+1)
			return
		}
		writeFixtureResponse(t, w, searchResponse(rows[index]).Encode().Encode())
	}))
	remote := NewSearcher(config).(searcher)
	budget := newRemoteQueryBudget()
	budget.decodedBytesRemaining = 3 + remoteMetadataTitleByteLimit
	response, _ := remote.searchVariants(
		t.Context(),
		searchcore.Request{Terms: []string{"amber"}, Limit: 2},
		[]string{"amber", "ambers"},
		nil,
		budget,
	)
	if calls.Load() != 2 || len(response.Results) != 2 || len(response.PartialFailures) != 0 {
		t.Fatalf(
			"calls = %d, rows = %d, failures = %#v",
			calls.Load(), len(response.Results), response.PartialFailures,
		)
	}
	authors := make(map[string]string, len(response.Results))
	for _, result := range response.Results {
		authors[result.URLHash] = result.Author
	}
	if len(authors[hashFor("author-one").String()]) != remoteMetadataAuthorByteLimit ||
		authors[hashFor("author-two").String()] != "Bea" || budget.decodedBytesRemaining != 0 {
		t.Fatalf("authors = %#v, title budget = %d", authors, budget.decodedBytesRemaining)
	}
}

func TestPeerResponseKeepsRowsWithUnusableAuthors(t *testing.T) {
	for _, test := range []struct {
		name   string
		author string
	}{
		{"malformed", "x|invalid"},
		{"oversized", yagomodel.EncodeCompactWireForm(strings.Repeat("a", 2049))},
	} {
		t.Run(test.name, func(t *testing.T) {
			rows := peerAuthorRows(t)
			rows[1].Properties[yagomodel.URLMetaAuthor] = test.author
			results, err := peerAuthorResults(t.Context(), rows, newRemoteQueryBudget())
			if err != nil {
				t.Fatal(err)
			}
			assertPeerAuthors(t, results, []string{"Ada", "", "Bea"})
		})
	}
}

func TestPeerResponseKeepsAuthorsForDuplicateHashes(t *testing.T) {
	rows := peerAuthorRows(t)[:2]
	rows[1].Properties[yagomodel.URLMetaHash] = rows[0].Properties[yagomodel.URLMetaHash]
	rows[1].Properties[yagomodel.URLMetaWordReference] = rows[0].Properties[yagomodel.URLMetaWordReference]
	results, err := peerAuthorResults(t.Context(), rows, newRemoteQueryBudget())
	if err != nil {
		t.Fatal(err)
	}
	assertPeerAuthors(t, results, []string{"Ada", "Cid"})
}

func TestPeerResponsePreservesTitlesAfterAuthors(t *testing.T) {
	rows := peerAuthorRows(t)
	budget := newRemoteQueryBudget()
	budget.decodedBytesRemaining = 6
	results, err := peerAuthorResults(t.Context(), rows, budget)
	if err != nil {
		t.Fatal(err)
	}
	assertPeerAuthors(t, results, []string{"Ada", "Cid", "Bea"})
	if budget.decodedBytesRemaining != 0 {
		t.Fatalf("remaining decoded bytes = %d, want 0", budget.decodedBytesRemaining)
	}
}

func TestPeerResponsePreservesLaterPeerTitles(t *testing.T) {
	rows := peerAuthorRows(t)
	budget := newRemoteQueryBudget()
	budget.decodedBytesRemaining = 7
	response, _ := (searcher{weights: weightsOrDefault(nil)}).responseWithinBudget(
		t.Context(),
		searchcore.Request{Limit: 2},
		[]peerSearchResult{
			{peer: yagomodel.Seed{Hash: "peer-a"}, response: searchResponse(rows[0])},
			{peer: yagomodel.Seed{Hash: "peer-b"}, response: searchResponse(rows[1])},
		},
		nil,
		budget,
	)
	if len(response.PartialFailures) != 0 || len(response.Results) != 2 {
		t.Fatalf("results = %d, failures = %#v", len(response.Results), response.PartialFailures)
	}
	authors := make(map[string]string, len(response.Results))
	for _, result := range response.Results {
		authors[result.URLHash] = result.Author
	}
	if authors[hashFor("author-one").String()] != "Ada" ||
		authors[hashFor("author-two").String()] != "Cid" {
		t.Fatalf("authors = %#v", authors)
	}
}

func TestPeerAuthorUsesPagedRowLimit(t *testing.T) {
	rows := peerAuthorRows(t)
	response, _ := (searcher{weights: weightsOrDefault(nil)}).responseWithinBudget(
		t.Context(),
		searchcore.Request{Offset: 1, Limit: 1},
		[]peerSearchResult{{response: searchResponse(rows...)}},
		nil,
		newRemoteQueryBudget(),
	)
	if len(response.Results) != 1 || response.Results[0].Author != "Cid" {
		t.Fatalf("paged results = %#v", response.Results)
	}
}

func TestPeerAuthorDoesNotDisplaceLanguage(t *testing.T) {
	row := metadataRow(t, hashFor("author-language"), "a", "b")
	row.Properties[yagomodel.URLMetaAuthor] = yagomodel.EncodeBase64WireForm("cd")
	row.Properties["lang"] = "e"
	budget := newRemoteQueryBudget()
	budget.decodedBytesRemaining = 3
	result, err := searchResultWithinBudget(t.Context(), row, budget)
	if err != nil || result.Language != "e" || result.Author != "cd" ||
		budget.decodedBytesRemaining != 0 {
		t.Fatalf(
			"result = %#v, remaining = %d, err = %v",
			result,
			budget.decodedBytesRemaining,
			err,
		)
	}
}

func TestPeerResponsePropagatesRequiredMetadataErrors(t *testing.T) {
	rows := peerAuthorRows(t)
	rows[1].Properties[yagomodel.URLMetaColDescription] = "x|invalid"
	results, err := peerAuthorResults(t.Context(), rows, newRemoteQueryBudget())
	if err == nil || len(results) != 0 {
		t.Fatalf("results = %#v, err = %v", results, err)
	}
}

func TestPeerResponsePropagatesAuthorCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	rows := peerAuthorRows(t)
	results, err := peerAuthorResults(ctx, rows, newRemoteQueryBudget())
	if !errors.Is(err, context.Canceled) || len(results) != 0 {
		t.Fatalf("canceled results = %#v, err = %v", results, err)
	}
	result, err := searchResultWithinBudget(ctx, rows[0], newRemoteQueryBudget())
	if !errors.Is(err, context.Canceled) || result.Author != "" {
		t.Fatalf("canceled author = %q, err = %v", result.Author, err)
	}
}

func peerAuthorRows(t *testing.T) []yagomodel.URIMetadataRow {
	t.Helper()
	rows := []yagomodel.URIMetadataRow{
		metadataRow(t, hashFor("author-one"), "a", "a"),
		metadataRow(t, hashFor("author-two"), "b", "b"),
		metadataRow(t, hashFor("author-three"), "c", "c"),
	}
	for index, author := range []string{"Ada", "Cid", "Bea"} {
		rows[index].Properties[yagomodel.URLMetaAuthor] = yagomodel.EncodeBase64WireForm(author)
	}
	return rows
}

func peerAuthorResults(
	ctx context.Context, rows []yagomodel.URIMetadataRow, budget *remoteQueryBudget,
) ([]searchcore.Result, error) {
	request := searchcore.Request{Limit: len(rows)}
	return searchResultsWithinBudget(
		ctx,
		request,
		rows,
		newRemoteScorer(nil, DefaultRankingWeights()),
		budget,
	)
}

func assertPeerAuthors(t *testing.T, results []searchcore.Result, want []string) {
	t.Helper()
	if len(results) != len(want) {
		t.Fatalf("peer results = %d, want %d", len(results), len(want))
	}
	for index, result := range results {
		if result.Author != want[index] {
			t.Errorf("row %d author = %q, want %q", index, result.Author, want[index])
		}
	}
}

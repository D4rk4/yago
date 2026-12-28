package yagonode

import (
	"fmt"
	"slices"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
	"github.com/D4rk4/yago/yagonode/internal/searchsession"
	"github.com/D4rk4/yago/yagonode/internal/urldenylist"
)

func TestPublicContinuationPageAppliesNewDenylistRule(t *testing.T) {
	index, err := searchindex.NewBleveMemoryIndex(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	for number := range 12 {
		if err := index.Index(t.Context(), documentstore.Document{
			NormalizedURL: fmt.Sprintf("https://item%02d.example/", number),
			Title:         "amber lantern",
			ExtractedText: "amber lantern",
			Language:      "en",
		}); err != nil {
			t.Fatal(err)
		}
	}
	denylist := openDenylistStore(t, nil)
	search := assemblePublicSearcher(
		newLocalRankingSearcher(index, nil, nil),
		nil,
		publicSearchAssembly{denylist: denylist},
	)
	page := func(offset int) searchcore.Response {
		t.Helper()
		response, err := search.Search(t.Context(), searchcore.Request{
			Query: "amber lantern", Source: searchcore.SourceLocal, Limit: 3, Offset: offset,
		})
		if err != nil {
			t.Fatal(err)
		}

		return response
	}
	page(0)
	before := page(3)
	if len(before.Results) != 3 || before.TotalResults != 12 {
		t.Fatalf("continuation page before the rule = %+v", before)
	}

	denied := before.Results[1].URL
	if err := denylist.Add(t.Context(), urldenylist.KindURL, denied); err != nil {
		t.Fatal(err)
	}
	after := page(3)
	if want := []string{before.Results[0].URL, before.Results[2].URL}; !slices.Equal(
		resultURLs(after), want,
	) || after.TotalResults != 11 {
		t.Fatalf(
			"page = %v total = %d, want %v and 11",
			resultURLs(after),
			after.TotalResults,
			want,
		)
	}
	if fresh := page(0); len(fresh.Results) != 3 || fresh.TotalResults != 11 {
		t.Fatalf("first page after the rule = %+v", fresh)
	}
	if refilled := page(3); len(refilled.Results) != 3 || refilled.TotalResults != 11 ||
		slices.Contains(resultURLs(refilled), denied) {
		t.Fatalf("continuation page after a new first page = %+v", refilled)
	}

	if _, err := denylist.Remove(t.Context(), urldenylist.KindURL, denied); err != nil {
		t.Fatal(err)
	}
	page(0)
	if restored := page(3); !slices.Equal(resultURLs(restored), resultURLs(before)) ||
		restored.TotalResults != 12 {
		t.Fatalf("continuation page after the removal = %+v", restored)
	}
}

func TestRecentSearchWindowAppliesNewDenylistRule(t *testing.T) {
	denylist := openDenylistStore(t, nil)
	window := withDenylistFilteredWindow(searchsession.NewStableWindow(&fakeSearcher{
		resp: resultsResponse(2, "https://denied.example/", "https://kept.example/"),
	}), denylist)
	request := searchcore.Request{Query: "amber", Limit: 10}
	if _, err := window.Search(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	if recent, ok := window.Recent(request); !ok || len(recent.Results) != 2 {
		t.Fatalf("recent window without a rule = %+v, %t", recent, ok)
	}
	for _, step := range []struct {
		domain string
		urls   []string
	}{
		{domain: "denied.example", urls: []string{"https://kept.example/"}},
		{domain: "kept.example"},
	} {
		if err := denylist.Add(t.Context(), urldenylist.KindDomain, step.domain); err != nil {
			t.Fatal(err)
		}
		recent, ok := window.Recent(request)
		if ok != (len(step.urls) > 0) || !slices.Equal(resultURLs(recent), step.urls) {
			t.Fatalf("recent window after %s = %+v, %t", step.domain, recent, ok)
		}
	}
	if _, ok := window.Recent(searchcore.Request{Query: "other"}); ok {
		t.Fatal("a missing window was reported as present")
	}
}

func TestDenylistFilteredWindowWithoutDenylistIsUnchanged(t *testing.T) {
	window := searchsession.NewStableWindow(&fakeSearcher{})
	if withDenylistFilteredWindow(window, nil) != window {
		t.Fatal("a nil denylist changed the window")
	}
}

func resultURLs(response searchcore.Response) []string {
	urls := make([]string, 0, len(response.Results))
	for _, result := range response.Results {
		urls = append(urls, result.URL)
	}

	return urls
}

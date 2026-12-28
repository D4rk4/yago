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
	if after := page(3); len(after.Results) != 3 || after.TotalResults != 11 ||
		slices.Contains(resultURLs(after), denied) {
		t.Fatalf("continuation page after the rule = %+v", after)
	}

	if _, err := denylist.Remove(t.Context(), urldenylist.KindURL, denied); err != nil {
		t.Fatal(err)
	}
	if restored := page(3); !slices.Equal(resultURLs(restored), resultURLs(before)) ||
		restored.TotalResults != 12 {
		t.Fatalf("continuation page after the removal = %+v", restored)
	}
}

func TestNewDenylistRuleEndsEarlierSearchWindows(t *testing.T) {
	denylist := openDenylistStore(t, nil)
	response := resultsResponse(
		4,
		"https://denied.example/one", "https://denied.example/two",
		"https://kept.example/three", "https://kept.example/four",
	)
	response.Facets = []searchcore.FacetGroup{{Name: "host"}}
	inner := withDenylistFilter(&fakeSearcher{resp: response}, denylist)
	window := newDenylistSessionWindow(denylist, func() searchsession.StableWindow {
		return searchsession.NewStableWindow(inner)
	})
	first := searchcore.Request{Query: "amber", Limit: 2}
	second := searchcore.Request{Query: "amber", Limit: 2, Offset: 2}
	if page, err := window.Search(t.Context(), first); err != nil || len(page.Facets) != 1 {
		t.Fatalf("first page without a rule = %+v, %v", page, err)
	}
	if recent, ok := window.Recent(first); !ok || recent.TotalResults != 4 {
		t.Fatalf("recent window without a rule = %+v, %t", recent, ok)
	}
	if err := denylist.Add(t.Context(), urldenylist.KindDomain, "denied.example"); err != nil {
		t.Fatal(err)
	}
	if recent, ok := window.Recent(first); ok {
		t.Fatalf("recent window of the earlier rules = %+v", recent)
	}
	page, err := window.Search(t.Context(), second)
	if err != nil || len(page.Results) != 0 || page.TotalResults != 2 || len(page.Facets) != 0 ||
		page.Availability.TotalLowerBound {
		t.Fatalf("second page after the rule = %+v, %v", page, err)
	}
	recent, ok := window.Recent(first)
	want := []string{"https://kept.example/three", "https://kept.example/four"}
	if !ok || !slices.Equal(resultURLs(recent), want) {
		t.Fatalf("recent window after the rule = %+v, %t", recent, ok)
	}
}

func TestSearchWindowWithoutDenylistIsUnchanged(t *testing.T) {
	window := searchsession.NewStableWindow(&fakeSearcher{})
	if newDenylistSessionWindow(
		nil,
		func() searchsession.StableWindow { return window },
	) != window {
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

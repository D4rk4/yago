package websearch

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func TestFallbackDropsUnrelatedProviderResultsAndSeedsOnlyVerified(t *testing.T) {
	provider := &stubProvider{results: []Result{
		{Title: "Православие — энциклопедия", URL: "https://example.org/faith"},
		{Title: "YouTube", URL: "https://www.youtube.com/", Snippet: "Share your videos"},
	}}
	seeder := &stubSeeder{done: make(chan struct{})}
	searcher := NewFallbackSearcher(&stubSearcher{}, provider, enabled, WithSeeder(seeder))

	resp, err := searcher.Search(
		context.Background(),
		searchcore.Request{
			Query: "православие", Terms: []string{"православие"},
			Limit: 10, Verify: searchcore.VerifyFalse,
		},
	)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(resp.Results) != 1 || resp.Results[0].URL != "https://example.org/faith" {
		t.Fatalf("results = %#v", resp.Results)
	}
	if resp.TotalResults != 1 {
		t.Fatalf("total = %d, want 1", resp.TotalResults)
	}
	select {
	case <-seeder.done:
	case <-time.After(time.Second):
		t.Fatal("verified result seeding did not run")
	}
	if seeder.calls != 1 || len(seeder.urls) != 1 || seeder.urls[0] != "https://example.org/faith" {
		t.Fatalf("seeder = %#v", seeder)
	}
}

func TestParallelSearchRequiresRelevantRowsWhenVerifyFalse(t *testing.T) {
	provider := &stubProvider{results: []Result{
		{Title: "Unrelated reference", URL: "https://noise.example/"},
		{Title: "Alpha beta guide", URL: "https://query.example/guide"},
	}}
	seeder := &stubSeeder{done: make(chan struct{})}
	searcher := NewParallelSearcher(&stubSearcher{}, provider, enabled, WithSeeder(seeder))

	response, err := searcher.Search(t.Context(), searchcore.Request{
		Query: "alpha beta", Source: searchcore.SourceGlobal,
		Limit: 10, Verify: searchcore.VerifyFalse,
	})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(response.Results) != 1 || response.Results[0].URL != "https://query.example/guide" {
		t.Fatalf("results = %#v", response.Results)
	}
	select {
	case <-seeder.done:
	case <-time.After(time.Second):
		t.Fatal("verified result seeding did not run")
	}
	seeder.mutex.Lock()
	seeded := append([]string(nil), seeder.urls...)
	seeder.mutex.Unlock()
	if len(seeded) != 1 || seeded[0] != "https://query.example/guide" {
		t.Fatalf("seeded = %#v", seeded)
	}
}

func TestIrrelevantWebOnlyAnswersStayHonestEmptyInBothModes(t *testing.T) {
	provider := func() *stubProvider {
		return &stubProvider{results: []Result{{
			Title: "Unrelated reference", URL: "https://noise.example/",
		}}}
	}
	fallback := NewFallbackSearcher(&stubSearcher{}, provider(), enabled, WithSeeder(&stubSeeder{}))
	parallel := NewParallelSearcher(&stubSearcher{}, provider(), enabled, WithSeeder(&stubSeeder{}))
	fallbackSchedules := 0
	parallelSchedules := 0
	fallback.spawnSeedWork = func(string, context.Context, func(context.Context)) bool {
		fallbackSchedules++
		return true
	}
	parallel.fallback.spawnSeedWork = func(string, context.Context, func(context.Context)) bool {
		parallelSchedules++
		return true
	}
	for _, test := range []struct {
		name     string
		searcher searchcore.Searcher
		seeded   func() int
	}{
		{name: "supplement", searcher: fallback, seeded: func() int { return fallbackSchedules }},
		{name: "always", searcher: parallel, seeded: func() int { return parallelSchedules }},
	} {
		t.Run(test.name, func(t *testing.T) {
			response, err := test.searcher.Search(t.Context(), searchcore.Request{
				Query: "alpha beta", Source: searchcore.SourceGlobal,
				Limit: 10, Verify: searchcore.VerifyFalse,
			})
			if err != nil || len(response.Results) != 0 || len(response.PartialFailures) != 0 {
				t.Errorf("response = %#v, error = %v", response, err)
			}
			if test.seeded() != 0 {
				t.Fatalf("seed scheduling calls = %d, want zero", test.seeded())
			}
		})
	}
}

func TestVerifiedWebResultsKeepOnlyConfirmedConditions(t *testing.T) {
	req := searchcore.Request{
		Query: `"amber lantern" -inurl:forum`, Terms: []string{"amber", "lantern"},
		RequiredPhrases: []string{"amber lantern"}, ExcludedInURL: []string{"forum"},
	}
	results := []Result{
		{Title: "amber lantern", URL: "https://example.test/good"},
		{Title: "amber distant lantern", URL: "https://example.test/unconfirmed"},
		{Title: "amber lantern", URL: "https://example.test/forum"},
	}
	got := verifiedWebResults(req, results)
	if len(got) != 1 || got[0].URL != results[0].URL {
		t.Fatalf("results = %#v", got)
	}
}

func TestVerifiedWebResultsRequiresRelevanceWhenVerifyFalse(t *testing.T) {
	results := []Result{
		{Title: "unrelated", URL: "https://example.org/"},
		{Title: "Mind the gap", URL: "https://example.org/gap"},
	}
	kept := verifiedWebResults(
		searchcore.Request{Query: "gap", Verify: searchcore.VerifyFalse},
		results,
	)
	if len(kept) != 1 || kept[0] != results[1] {
		t.Fatalf("verified results = %#v", kept)
	}
}

func TestResultsMentioningTermsRequireBoundedDistinctCoverage(t *testing.T) {
	results := []Result{
		{Title: "alpha only", URL: "https://weak.example/"},
		{Title: "alpha beta", URL: "https://first.example/"},
		{Snippet: "beta gamma", URL: "https://second.example/"},
		{Title: "unrelated", URL: "https://other.example/"},
	}

	got := resultsMentioningTerms([]string{"alpha", "ALPHA", "beta", "gamma"}, results)
	if len(got) != 2 || got[0].URL != "https://first.example/" ||
		got[1].URL != "https://second.example/" {
		t.Fatalf("results = %#v", got)
	}
}

func TestResultsMentioningTermsRequireBothTermsInTwoTermQuery(t *testing.T) {
	results := []Result{
		{Title: "alpha only", URL: "https://weak.example/"},
		{Title: "alpha beta", URL: "https://strong.example/"},
	}

	got := resultsMentioningTerms([]string{"alpha", "beta"}, results)
	if len(got) != 1 || got[0].URL != "https://strong.example/" {
		t.Fatalf("results = %#v", got)
	}
}

func TestResultsMentioningTermsKeepAmbiguousCrossLanguageWords(t *testing.T) {
	results := []Result{
		{Title: "Spyder history", URL: "https://weak.example/"},
		{Title: "Can-Am Spyder guide", URL: "https://strong.example/"},
	}

	got := resultsMentioningTerms([]string{"can", "am", "spyder"}, results)
	if len(got) != 1 || got[0].URL != "https://strong.example/" {
		t.Fatalf("results = %#v", got)
	}
}

func TestResultsMentioningTermsAcceptTwoAmbiguousWordsWhenBothMatch(t *testing.T) {
	results := []Result{{Title: "Can Spyder owners guide", URL: "https://strong.example/"}}

	got := resultsMentioningTerms([]string{"can", "spyder"}, results)
	if len(got) != 1 || got[0].URL != "https://strong.example/" {
		t.Fatalf("results = %#v", got)
	}
}

func TestResultsMentioningTermsRetainOrdinaryFunctionWordRequirements(t *testing.T) {
	results := []Result{
		{Title: "Weather forecast", URL: "https://weak.example/"},
		{Title: "What is weather forecast", URL: "https://strong.example/"},
	}

	got := resultsMentioningTerms([]string{"what", "is", "the", "weather"}, results)
	if len(got) != 1 || got[0].URL != "https://strong.example/" {
		t.Fatalf("results = %#v", got)
	}
}

func TestVerifiedWebResultsEnforcesStructuredConstraints(t *testing.T) {
	tests := []struct {
		name     string
		request  searchcore.Request
		accepted Result
		rejected Result
	}{
		{
			name: "site host", request: searchcore.Request{SiteHost: "example.org"},
			accepted: Result{URL: "https://www.example.org/guide.pdf"},
			rejected: Result{URL: "https://docs.example.org/guide.pdf"},
		},
		{
			name: "www site host", request: searchcore.Request{SiteHost: "www.example.org"},
			accepted: Result{URL: "https://example.org/guide.pdf"},
			rejected: Result{URL: "https://www.docs.example.org/guide.pdf"},
		},
		{
			name: "top level domain", request: searchcore.Request{TLD: ".org"},
			accepted: Result{URL: "https://example.org/guide.pdf"},
			rejected: Result{URL: "https://example.com/guide.pdf"},
		},
		{
			name:     "international site host",
			request:  searchcore.Request{SiteHost: "xn--bcher-kva.example"},
			accepted: Result{URL: "https://bücher.example/guide.pdf"},
			rejected: Result{URL: "https://bucher.example/guide.pdf"},
		},
		{
			name: "international top level domain", request: searchcore.Request{TLD: "рф"},
			accepted: Result{URL: "https://example.xn--p1ai/guide.pdf"},
			rejected: Result{URL: "https://example.com/guide.pdf"},
		},
		{
			name: "file type", request: searchcore.Request{FileType: ".PDF"},
			accepted: Result{URL: "https://example.org/guide.pdf?download=1"},
			rejected: Result{URL: "https://example.org/guide.html"},
		},
		{
			name: "url text", request: searchcore.Request{InURL: "GUIDE"},
			accepted: Result{URL: "https://example.org/guide.pdf"},
			rejected: Result{URL: "https://example.org/reference.pdf"},
		},
		{
			name: "excluded term", request: searchcore.Request{ExcludedTerms: []string{"java"}},
			accepted: Result{Title: "Golang tools", URL: "https://example.org/tools.pdf"},
			rejected: Result{Title: "Golang and Java tools", URL: "https://example.org/tools.pdf"},
		},
		{
			name:     "included parent domain",
			request:  searchcore.Request{IncludeDomains: []string{"example.org"}},
			accepted: Result{URL: "https://docs.example.org/guide.pdf"},
			rejected: Result{URL: "https://example.net/guide.pdf"},
		},
		{
			name:     "excluded parent domain",
			request:  searchcore.Request{ExcludeDomains: []string{"blocked.example"}},
			accepted: Result{URL: "https://allowed.example/guide.pdf"},
			rejected: Result{URL: "https://deep.blocked.example/guide.pdf"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			test.request.Verify = searchcore.VerifyFalse
			got := verifiedWebResults(test.request, []Result{test.accepted, test.rejected})
			if len(got) != 1 || got[0] != test.accepted {
				t.Fatalf("results = %#v", got)
			}
		})
	}
}

func TestVerifiedWebResultsRejectsMalformedConstrainedURL(t *testing.T) {
	got := verifiedWebResults(searchcore.Request{
		SiteHost: "example.org", Verify: searchcore.VerifyFalse,
	}, []Result{{URL: "://invalid"}})
	if len(got) != 0 {
		t.Fatalf("results = %#v", got)
	}
}

func TestVerifiedForQueryParsesPositiveQuotedTerms(t *testing.T) {
	results := []Result{
		{Title: "Mind the gap", URL: "https://example.org/gap"},
		{Title: "Rail fares", URL: "https://example.org/fares"},
		{Title: "Unrelated", URL: "https://example.org/other"},
	}

	kept := VerifiedForQuery(
		`site:example.org "mind the gap" -"rail fares"`,
		results,
	)
	if len(kept) != 1 || kept[0].URL != "https://example.org/gap" {
		t.Fatalf("verified quoted results = %#v", kept)
	}
}

func TestFallbackCascadeAcceptsRawQuotedQuery(t *testing.T) {
	provider := &stubProvider{results: []Result{
		{Title: "Mind the gap", URL: "https://example.org/gap"},
		{Title: "Rail fares", URL: "https://example.org/fares"},
	}}
	searcher := NewFallbackSearcher(&stubSearcher{}, provider, enabled)

	response, err := searcher.Search(t.Context(), searchcore.Request{
		Query: `site:example.org "mind the gap" -"rail fares"`, Limit: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if provider.calls != 1 || len(response.Results) != 1 ||
		response.Results[0].URL != "https://example.org/gap" {
		t.Fatalf("response = %#v provider calls = %d", response, provider.calls)
	}
}

// TestSeedingSurvivesTheCallersOwnConstraints separates the two halves of
// verification. Relevance decides whether a page is a discovery at all, and
// seeding must respect it -- the sibling test above pins that an unrelated row
// is never seeded. The caller's constraints decide what this request wanted
// served, and seeding must not respect them: a page the provider found and
// verified is worth crawling whether or not one caller narrowed the answer to a
// single site.
//
// Before the split, a constrained request discovered nothing and said nothing.
// The seeder received an empty list, which is indistinguishable in the journal
// from a provider that returned none, so a node could seed no crawl for hours
// while its provider was answering normally.
func TestSeedingSurvivesTheCallersOwnConstraints(t *testing.T) {
	provider := &stubProvider{results: []Result{
		{Title: "Montelibero wiki", URL: "https://monte.wiki/en/Montelibero"},
		{Title: "Montelibero org", URL: "https://montelibero.org/"},
	}}
	seeder := &stubSeeder{done: make(chan struct{})}
	searcher := NewFallbackSearcher(&stubSearcher{}, provider, enabled, WithSeeder(seeder))

	// The caller wants only one host served; both rows answer the query.
	resp, err := searcher.Search(context.Background(), searchcore.Request{
		Query: "montelibero", Terms: []string{"montelibero"}, Limit: 10,
		IncludeDomains: []string{"monte.wiki"},
	})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(resp.Results) != 1 || resp.Results[0].URL != "https://monte.wiki/en/Montelibero" {
		t.Fatalf("served = %#v, want only the requested host", resp.Results)
	}
	// Seeding is spawned per URL and runs asynchronously, so waiting for the
	// first call and reading the slice would race the second: an earlier
	// version of this test did exactly that and passed on timing alone.
	deadline := time.After(2 * time.Second)
	for {
		seeder.mutex.Lock()
		seeded := append([]string(nil), seeder.urls...)
		seeder.mutex.Unlock()
		if len(seeded) == 2 {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("seeded %v, want both discoveries regardless of the host filter", seeded)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// TestParallelSeedingSurvivesTheCallersOwnConstraints is the sibling of the
// test above for the searcher a node actually runs when web fallback is set to
// "always". The two searchers keep their own copy of the seeding decision, so a
// fix applied to one leaves the other narrowing discoveries by the caller's
// filter -- which is the configuration the reference deployment runs.
func TestParallelSeedingSurvivesTheCallersOwnConstraints(t *testing.T) {
	provider := &stubProvider{results: []Result{
		{Title: "Montelibero wiki", URL: "https://monte.wiki/en/Montelibero"},
		{Title: "Montelibero org", URL: "https://montelibero.org/"},
	}}
	seeder := &stubSeeder{done: make(chan struct{})}
	primary := &stubSearcher{resp: searchcore.Response{
		Results:      []searchcore.Result{{Title: "Local", URL: "https://local.example/"}},
		TotalResults: 1,
	}}
	searcher := NewParallelSearcher(primary, provider, enabled, WithSeeder(seeder))

	if _, err := searcher.Search(context.Background(), searchcore.Request{
		Query: "montelibero", Terms: []string{"montelibero"}, Limit: 10,
		IncludeDomains: []string{"monte.wiki"},
	}); err != nil {
		t.Fatalf("search: %v", err)
	}

	deadline := time.After(2 * time.Second)
	for {
		seeder.mutex.Lock()
		seeded := append([]string(nil), seeder.urls...)
		seeder.mutex.Unlock()
		if len(seeded) == 2 {
			return
		}
		select {
		case <-deadline:
			t.Fatalf("seeded %v, want both discoveries regardless of the host filter", seeded)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// TestSeedingRecordsWhyNothingTravelled pins the record that makes an idle
// seeder diagnosable. Every refusal below the searcher was silent: a closed
// live toggle refuses inside AdmitCrawlSeedURL, so resultURLs returns an empty
// list and Seed is never reached at all, which in the journal looked exactly
// like a provider that returned nothing. The pair of counts is what separates
// them -- rows arrived, none was admitted -- and without it the only way to
// tell was to read the code and guess, which is what this took.
func TestSeedingRecordsWhyNothingTravelled(t *testing.T) {
	var output bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	})))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })

	provider := &stubProvider{results: []Result{
		{Title: "Montelibero wiki", URL: "https://monte.wiki/en/Montelibero"},
		{Title: "Montelibero org", URL: "https://montelibero.org/"},
	}}
	// A seeder that admits nothing, which is what a closed gate looks like from
	// here.
	searcher := NewFallbackSearcher(
		&stubSearcher{}, provider, enabled, WithSeeder(refusingSeeder{}))

	if _, err := searcher.Search(context.Background(), searchcore.Request{
		Query: "montelibero", Terms: []string{"montelibero"}, Limit: 10,
	}); err != nil {
		t.Fatalf("search: %v", err)
	}

	logged := output.String()
	if !strings.Contains(logged, msgWebSeedConsidered) {
		t.Fatalf("no seeding record: %s", logged)
	}
	if !strings.Contains(logged, `"results":2`) || !strings.Contains(logged, `"admitted":0`) {
		t.Fatalf("record must show rows arriving and none admitted: %s", logged)
	}
	for _, secret := range []string{"montelibero", "?q="} {
		if strings.Contains(logged, secret) {
			t.Fatalf("seeding record exposed %q: %s", secret, logged)
		}
	}
}

type refusingSeeder struct{}

func (refusingSeeder) Seed(context.Context, []string) {}

func (refusingSeeder) AdmitCrawlSeedURL(string) (string, bool) { return "", false }

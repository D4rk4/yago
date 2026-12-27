package crawlresults

import (
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/memvault"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
)

func assertCrawlCandidatePageOrigin(t *testing.T, index *searchindex.BleveDiskIndex, url string) {
	t.Helper()
	results, err := index.Search(t.Context(), searchindex.SearchRequest{
		Query: "amber", MaxResults: 10, CandidateOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, result := range results.Results {
		if result.URL == url {
			if result.Origin != documentstore.ContentOriginPage {
				t.Errorf("candidate origin = %q, want page", result.Origin)
			}
			return
		}
	}
	t.Fatalf("candidate missing for %s", url)
}

func TestCrawlDeliveryWithoutFetchTimeRetainsPageOrigin(t *testing.T) {
	storage, err := memvault.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = storage.Close() }()
	directory, receiver, err := documentstore.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	index, err := searchindex.NewBleveDiskIndex(t.Context(), t.TempDir(), directory, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = index.Close() }()
	consumer := NewIngestConsumerWithIndex(
		nil,
		receiver,
		index,
		observationURLReceiver{},
		observationPostingReceiver{},
	)
	consumer.GateQuality(emptyTextGate)
	for _, tc := range []struct {
		name    string
		fetched time.Time
	}{
		{name: "zero fetch time"},
		{name: "known fetch time", fetched: time.Unix(1, 0).UTC()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url := "https://example.test/" + map[bool]string{true: "zero", false: "known"}[tc.fetched.IsZero()]
			outcome := ""
			consumer.absorb(t.Context(), qualityDelivery(url, yagocrawlcontract.DocumentIngest{
				NormalizedURL: url, Title: "amber page", ExtractedText: "amber document words",
				ContentType: "text/html", FetchedAt: tc.fetched,
			}, &outcome))
			document, found, err := directory.Document(t.Context(), url)
			if err != nil || !found || outcome != "ack" {
				t.Fatalf("outcome = %q, found = %t, error = %v", outcome, found, err)
			}
			if document.Origin != documentstore.ContentOriginPage ||
				!document.FetchedAt.Equal(tc.fetched) {
				t.Errorf("stored origin = %q, fetch time = %v", document.Origin, document.FetchedAt)
			}
			assertCrawlCandidatePageOrigin(t, index, url)
		})
	}
}

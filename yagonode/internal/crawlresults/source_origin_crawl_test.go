package crawlresults

import (
	"reflect"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/memvault"
)

func TestCrawlReplacesPeerCopyButEmptyRenderDoesNot(t *testing.T) {
	storage, err := memvault.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = storage.Close() }()
	directory, receiver, err := documentstore.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	const url = "https://example.test/peer-copy"
	copy := documentstore.Document{
		NormalizedURL: url, Title: "Peer copy", ExtractedText: "Useful peer snippet",
		Origin: documentstore.ContentOriginPeer, PeerIdentities: []string{"hash:AAAAAAAAAAAA"},
	}
	if _, err := receiver.Receive(t.Context(), []documentstore.Document{copy}); err != nil {
		t.Fatal(err)
	}
	observer := &qualityObserver{}
	consumer := newQualityConsumer(receiver, observer)
	emptyOutcome := ""
	consumer.absorb(t.Context(), qualityDelivery(url, yagocrawlcontract.DocumentIngest{
		NormalizedURL: url, Title: "Empty render", FetchedAt: time.Unix(2, 0),
	}, &emptyOutcome))
	stored, found, err := directory.Document(t.Context(), url)
	if err != nil || !found || emptyOutcome != "empty" || stored.Title != copy.Title ||
		stored.ExtractedText != copy.ExtractedText || stored.Origin != copy.Origin ||
		!reflect.DeepEqual(
			stored.PeerIdentities,
			copy.PeerIdentities,
		) || !stored.FetchedAt.IsZero() {
		t.Fatalf(
			"empty outcome = %q, document = %#v, found = %t, error = %v",
			emptyOutcome,
			stored,
			found,
			err,
		)
	}
	pageOutcome := ""
	fetched := time.Unix(3, 0)
	consumer.absorb(t.Context(), qualityDelivery(url, yagocrawlcontract.DocumentIngest{
		NormalizedURL: url, Title: "Downloaded page", ExtractedText: "Complete downloaded text",
		ContentType: "text/html", FetchedAt: fetched,
	}, &pageOutcome))
	stored, found, err = directory.Document(t.Context(), url)
	if err != nil || !found || pageOutcome != "ack" || stored.Title != "Downloaded page" ||
		stored.ExtractedText != "Complete downloaded text" || stored.Origin != documentstore.ContentOriginPage ||
		len(stored.PeerIdentities) != 0 || !stored.FetchedAt.Equal(fetched) {
		t.Fatalf(
			"page outcome = %q, document = %#v, found = %t, error = %v",
			pageOutcome,
			stored,
			found,
			err,
		)
	}
}

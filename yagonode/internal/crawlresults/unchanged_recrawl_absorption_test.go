package crawlresults_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

type unchangedRecrawlObserver struct {
	recordingObserver
	unchanged int
}

func (o *unchangedRecrawlObserver) ObserveUnchangedRecrawl() { o.unchanged++ }

type recrawlIndexDelivery struct {
	metadata int
	postings int
}

func (n *recrawlNode) indexDelivery() recrawlIndexDelivery {
	return recrawlIndexDelivery{metadata: n.urls.calls, postings: n.postings.calls}
}

func (n *recrawlNode) requireIndexDelivery(
	t *testing.T,
	before recrawlIndexDelivery,
	delivered bool,
) {
	t.Helper()
	after := n.indexDelivery()
	if delivered && (after.metadata == before.metadata || after.postings == before.postings) {
		t.Fatalf(
			"index delivery = %+v after %+v, want metadata and postings delivered",
			after,
			before,
		)
	}
	if !delivered && after != before {
		t.Fatalf("index delivery = %+v after %+v, want none", after, before)
	}
}

func openObservedRecrawlNode(t *testing.T) (*recrawlNode, *unchangedRecrawlObserver) {
	t.Helper()
	node := openRecrawlNode(t, t.TempDir())
	observer := &unchangedRecrawlObserver{}
	node.observer = observer

	return node, observer
}

func recrawlFetch(day int) time.Time {
	return recrawlFirstFetch.Add(time.Duration(day) * 24 * time.Hour)
}

func TestUnchangedRecrawlIsCountedOncePerPage(t *testing.T) {
	for _, path := range recrawlPaths {
		t.Run(path.name, func(t *testing.T) {
			node, observer := openObservedRecrawlNode(t)
			node.requireSettled(t, "ack", path.bulk,
				path.pages("Harbor ledger", "alpha soundings", recrawlFetch(0))...)
			if observer.unchanged != 0 || observer.absorbed != len(path.urls) {
				t.Fatalf("first fetch observed unchanged=%d absorbed=%d",
					observer.unchanged, observer.absorbed)
			}

			node.requireSettled(t, "ack", path.bulk,
				path.pages("Harbor ledger", "alpha soundings", recrawlFetch(1))...)

			if observer.unchanged != len(path.urls) || observer.absorbed != 2*len(path.urls) {
				t.Fatalf("unchanged recrawl observed unchanged=%d absorbed=%d, want %d and %d",
					observer.unchanged, observer.absorbed, len(path.urls), 2*len(path.urls))
			}
		})
	}
}

func TestUnchangedRedirectRecrawlKeepsRequestedSchedule(t *testing.T) {
	const source = "https://example.test/requested"
	const target = "https://example.org/harbor"
	node, observer := openObservedRecrawlNode(t)
	path := recrawlPath{urls: []string{target}}
	first := path.pages("Harbor ledger", "alpha soundings", recrawlFetch(0))[0]
	first.RedirectSourceURL = source
	first.ProfileHandle = "profile"
	node.requireSettled(t, "ack", true, first)
	before := node.indexDelivery()
	next := path.pages("Harbor ledger", "alpha soundings", recrawlFetch(1))[0]
	next.RedirectSourceURL = source
	next.ProfileHandle = first.ProfileHandle
	node.requireSettled(t, "ack", true, next)
	node.requireIndexDelivery(t, before, false)
	if observer.unchanged != 1 || node.recorder.url != source ||
		node.recorder.handle != first.ProfileHandle || !node.recorder.fetched.Equal(recrawlFetch(1)) {
		t.Fatalf("unchanged=%d recorder=%+v", observer.unchanged, node.recorder)
	}
}

func TestChangedRecrawlDeliversTheIndexAndTheNextUnchangedRecrawlDoesNot(t *testing.T) {
	for _, path := range recrawlPaths {
		t.Run(path.name, func(t *testing.T) {
			node, observer := openObservedRecrawlNode(t)
			node.requireSettled(t, "ack", path.bulk,
				path.pages("Harbor ledger", "alpha soundings", recrawlFetch(0))...)
			before := node.indexDelivery()

			node.requireSettled(t, "ack", path.bulk,
				path.pages("Harbor ledger", "beta soundings", recrawlFetch(1))...)

			node.requireIndexDelivery(t, before, true)
			if observer.unchanged != 0 {
				t.Fatalf("changed recrawl counted as unchanged %d times", observer.unchanged)
			}
			before = node.indexDelivery()

			node.requireSettled(t, "ack", path.bulk,
				path.pages("Harbor ledger", "beta soundings", recrawlFetch(2))...)

			node.requireIndexDelivery(t, before, false)
			if observer.unchanged != len(path.urls) {
				t.Fatalf("unchanged recrawls = %d, want %d", observer.unchanged, len(path.urls))
			}
			node.requireStoredFetchTimes(t, path.urls, recrawlFetch(1))
		})
	}
}

type documentReceiverOnly struct {
	documentstore.DocumentReceiver
}

func TestRecrawlWithoutAnAbsorbedRevisionTakesOneFullIngest(t *testing.T) {
	for _, path := range recrawlPaths {
		t.Run(path.name, func(t *testing.T) {
			node, observer := openObservedRecrawlNode(t)
			comparing := node.receiver
			node.receiver = documentReceiverOnly{comparing}
			node.requireSettled(t, "ack", path.bulk,
				path.pages("Harbor ledger", "alpha soundings", recrawlFetch(0))...)
			before := node.indexDelivery()
			node.requireSettled(t, "ack", path.bulk,
				path.pages("Harbor ledger", "alpha soundings", recrawlFetch(1))...)
			node.requireIndexDelivery(t, before, true)
			node.receiver = comparing
			before = node.indexDelivery()

			node.requireSettled(t, "ack", path.bulk,
				path.pages("Harbor ledger", "alpha soundings", recrawlFetch(2))...)

			node.requireIndexDelivery(t, before, true)
			if observer.unchanged != 0 {
				t.Fatalf("recrawl without an absorbed revision counted as unchanged %d times",
					observer.unchanged)
			}
			before = node.indexDelivery()

			node.requireSettled(t, "ack", path.bulk,
				path.pages("Harbor ledger", "alpha soundings", recrawlFetch(3))...)

			node.requireIndexDelivery(t, before, false)
			if observer.unchanged != len(path.urls) {
				t.Fatalf("unchanged recrawls = %d, want %d", observer.unchanged, len(path.urls))
			}
		})
	}
}

func TestRecrawlWithoutObservationHistoryAlwaysTakesTheFullIngest(t *testing.T) {
	for _, path := range recrawlPaths {
		t.Run(path.name, func(t *testing.T) {
			node, observer := openObservedRecrawlNode(t)
			node.history = nil
			node.requireSettled(t, "ack", path.bulk,
				path.pages("Harbor ledger", "alpha soundings", recrawlFetch(0))...)
			before := node.indexDelivery()

			node.requireSettled(t, "ack", path.bulk,
				path.pages("Harbor ledger", "alpha soundings", recrawlFetch(1))...)

			node.requireIndexDelivery(t, before, true)
			if observer.unchanged != 0 {
				t.Fatalf("unordered recrawl counted as unchanged %d times", observer.unchanged)
			}
		})
	}
}

func TestRecrawlAfterAnInterruptedRevisionTakesTheFullIngest(t *testing.T) {
	for _, path := range recrawlPaths {
		t.Run(path.name, func(t *testing.T) {
			node, observer := openObservedRecrawlNode(t)
			node.requireSettled(t, "ack", path.bulk,
				path.pages("Harbor ledger", "alpha soundings", recrawlFetch(0))...)
			node.postings.err = errors.New("posting store interrupted")
			node.requireSettled(t, "nak", path.bulk,
				path.pages("Harbor ledger", "beta soundings", recrawlFetch(1))...)
			node.requireSettled(t, "nak", path.bulk,
				path.pages("Harbor ledger", "alpha soundings", recrawlFetch(2))...)
			node.postings.err = nil
			before := node.indexDelivery()

			node.requireSettled(t, "ack", path.bulk,
				path.pages("Harbor ledger", "alpha soundings", recrawlFetch(3))...)

			node.requireIndexDelivery(t, before, true)
			if observer.unchanged != 0 {
				t.Fatalf("recrawl after an interrupted revision counted as unchanged %d times",
					observer.unchanged)
			}
			before = node.indexDelivery()

			node.requireSettled(t, "ack", path.bulk,
				path.pages("Harbor ledger", "alpha soundings", recrawlFetch(4))...)

			node.requireIndexDelivery(t, before, false)
		})
	}
}

func TestObservationWithoutADocumentClearsTheAbsorbedRevision(t *testing.T) {
	for _, interposed := range []struct {
		name    string
		removed bool
	}{
		{name: "metadata only"},
		{name: "removal", removed: true},
	} {
		for _, path := range recrawlPaths {
			t.Run(interposed.name+" "+path.name, func(t *testing.T) {
				node, observer := openObservedRecrawlNode(t)
				node.requireSettled(t, "ack", path.bulk,
					path.pages("Harbor ledger", "alpha soundings", recrawlFetch(0))...)
				withoutDocument := path.pages("", "", recrawlFetch(1))
				for index := range withoutDocument {
					withoutDocument[index].Document = yagocrawlcontract.DocumentIngest{}
					withoutDocument[index].Removed = interposed.removed
				}
				node.requireSettled(t, "ack", path.bulk, withoutDocument...)
				before := node.indexDelivery()

				node.requireSettled(t, "ack", path.bulk,
					path.pages("Harbor ledger", "alpha soundings", recrawlFetch(2))...)

				node.requireIndexDelivery(t, before, true)
				if observer.unchanged != 0 {
					t.Fatalf("recrawl after %s counted as unchanged %d times",
						interposed.name, observer.unchanged)
				}
			})
		}
	}
}

type failingRevisionComparison struct {
	documentstore.DocumentReceiver
	documentstore.DocumentLineageReserver
	err error
}

func (f failingRevisionComparison) SubmittedReservedRevisions(
	context.Context,
	documentstore.DocumentLineageReservation,
	[]documentstore.Document,
) ([]documentstore.SubmittedRevision, error) {
	return nil, f.err
}

func TestRecrawlIsRedeliveredWhenTheStoredRevisionCannotBeCompared(t *testing.T) {
	for _, path := range recrawlPaths {
		t.Run(path.name, func(t *testing.T) {
			node, observer := openObservedRecrawlNode(t)
			node.receiver = failingRevisionComparison{
				DocumentReceiver:        node.receiver,
				DocumentLineageReserver: node.receiver.(documentstore.DocumentLineageReserver),
				err:                     errors.New("stored revision read failed"),
			}
			before := node.indexDelivery()

			node.requireSettled(t, "nak", path.bulk,
				path.pages("Harbor ledger", "alpha soundings", recrawlFetch(0))...)

			node.requireIndexDelivery(t, before, false)
			if observer.absorbed != 0 || observer.deferred != len(path.urls) {
				t.Fatalf("observed absorbed=%d deferred=%d, want 0 and %d",
					observer.absorbed, observer.deferred, len(path.urls))
			}
			for _, url := range path.urls {
				if _, found, err := node.directory.Document(t.Context(), url); err != nil || found {
					t.Fatalf("document %s stored=%t err=%v, want none", url, found, err)
				}
			}
		})
	}
}

func TestChangedPageWithTheStoredFetchTimeIsIngestedInFull(t *testing.T) {
	for _, path := range recrawlPaths {
		t.Run(path.name, func(t *testing.T) {
			node, observer := openObservedRecrawlNode(t)
			node.requireSettled(t, "ack", path.bulk,
				path.pages("Harbor ledger", "alpha soundings", recrawlFetch(0))...)
			changed := path.pages("Harbor ledger", "beta soundings", recrawlFetch(1))
			for index := range changed {
				changed[index].Document.FetchedAt = recrawlFetch(0)
				changed[index].Document.IndexedAt = recrawlFetch(0)
			}
			before := node.indexDelivery()

			node.requireSettled(t, "ack", path.bulk, changed...)

			node.requireIndexDelivery(t, before, true)
			if observer.unchanged != 0 {
				t.Fatalf("changed page counted as unchanged %d times", observer.unchanged)
			}
			node.requireSearchable(t, "beta", path.urls, true)
		})
	}
}

func TestGroupWithOneChangedPageIngestsOnlyThatPage(t *testing.T) {
	for _, path := range recrawlPaths {
		if len(path.urls) != 2 {
			continue
		}
		t.Run(path.name, func(t *testing.T) {
			node, observer := openObservedRecrawlNode(t)
			harbor, pier := path.urls[:1], path.urls[1:]
			node.requireSettled(t, "ack", path.bulk,
				path.pages("Harbor ledger", "alpha soundings", recrawlFetch(0))...)
			recrawl := path.pages("Harbor ledger", "alpha soundings", recrawlFetch(1))
			recrawl[1].Document.ExtractedText = "beta soundings"
			before := node.indexDelivery()
			recorded := node.recorder.calls

			node.requireSettled(t, "ack", path.bulk, recrawl...)

			after := node.indexDelivery()
			if after.metadata != before.metadata+1 || after.postings != before.postings+1 {
				t.Fatalf("index delivery = %+v after %+v, want one more of each", after, before)
			}
			if observer.unchanged != 1 || observer.absorbed != 4 {
				t.Fatalf("observed unchanged=%d absorbed=%d, want 1 and 4",
					observer.unchanged, observer.absorbed)
			}
			if node.recorder.calls != recorded+2 {
				t.Fatalf("recorded fetches = %d, want %d", node.recorder.calls, recorded+2)
			}
			node.requireStoredFetchTimes(t, harbor, recrawlFetch(0))
			node.requireStoredFetchTimes(t, pier, recrawlFetch(1))
			node.requireSearchable(t, "beta", pier, true)
			node.requireSearchable(t, "beta", harbor, false)
			node.requireSearchable(t, "alpha", harbor, true)
		})
	}
}

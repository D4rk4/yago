package crawlresults

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

type qualityDirectory struct {
	previous documentstore.Document
	found    bool
	err      error
	lookup   string
	receipt  documentstore.Receipt
	storeErr error
	stored   []documentstore.Document
}

func (d *qualityDirectory) Receive(
	_ context.Context,
	docs []documentstore.Document,
) (documentstore.Receipt, error) {
	d.stored = append(d.stored, docs...)
	if d.storeErr == nil && !d.receipt.Busy && d.receipt.Rejected == 0 && len(docs) > 0 {
		d.previous = docs[len(docs)-1]
		d.found = true
	}
	return d.receipt, d.storeErr
}

func (d *qualityDirectory) Document(
	_ context.Context,
	url string,
) (documentstore.Document, bool, error) {
	d.lookup = url
	if len(d.stored) > 0 && documentstoreIdentity(d.previous) != url {
		return documentstore.Document{}, false, d.err
	}
	return d.previous, d.found, d.err
}

func documentstoreIdentity(document documentstore.Document) string {
	if document.NormalizedURL != "" {
		return document.NormalizedURL
	}
	return document.CanonicalURL
}

func (*qualityDirectory) Count(context.Context) (int, error) { return 0, nil }

type qualityObserver struct {
	noopIngestObserver
	refusals  []string
	demotions []string
}

func (o *qualityObserver) ObserveQualityRefusal(rule string) {
	o.refusals = append(o.refusals, rule)
}

func (o *qualityObserver) ObserveQualityDemotion(cause string) {
	o.demotions = append(o.demotions, cause)
}

func emptyTextGate(text string) string {
	if strings.TrimSpace(text) == "" {
		return "empty"
	}
	return ""
}

func qualityDelivery(
	url string,
	document yagocrawlcontract.DocumentIngest,
	outcome *string,
) IngestDelivery {
	return IngestDelivery{
		Batch:  yagocrawlcontract.IngestBatch{SourceURL: url, Document: document},
		Ack:    func(context.Context) error { *outcome = "ack"; return nil },
		Nak:    func(context.Context) error { *outcome = "nak"; return nil },
		Reject: func(_ context.Context, rule string) error { *outcome = rule; return nil },
	}
}

func newQualityConsumer(
	directory documentstore.DocumentReceiver,
	observer IngestObserver,
) *IngestConsumer {
	consumer := NewIngestConsumer(
		nil,
		directory,
		observationURLReceiver{},
		observationPostingReceiver{},
	)
	consumer.GateQuality(emptyTextGate)
	consumer.Observe(observer)
	return consumer
}

func TestMetadataAdmissionRequiresUsableMetadata(t *testing.T) {
	url := "https://example.org/page"
	for _, tc := range []struct {
		name     string
		document yagocrawlcontract.DocumentIngest
		want     string
	}{
		{"title", yagocrawlcontract.DocumentIngest{Title: "Title"}, "ack"},
		{"heading", yagocrawlcontract.DocumentIngest{Headings: []string{" ", "Heading"}}, "ack"},
		{"image URL", yagocrawlcontract.DocumentIngest{Images: []yagocrawlcontract.ImageMetadata{{}, {URL: "https://example.org/image"}}}, "ack"},
		{"image alternative", yagocrawlcontract.DocumentIngest{Images: []yagocrawlcontract.ImageMetadata{{AltText: "Figure"}}}, "ack"},
		{"blank metadata", yagocrawlcontract.DocumentIngest{Title: " ", Headings: []string{" "}, Images: []yagocrawlcontract.ImageMetadata{{AltText: " "}}}, "empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			directory := &qualityDirectory{}
			observer := &qualityObserver{}
			consumer := newQualityConsumer(directory, observer)
			tc.document.NormalizedURL = url
			outcome := ""
			consumer.absorb(t.Context(), qualityDelivery(url, tc.document, &outcome))
			if outcome != tc.want || (len(directory.stored) == 1) != (tc.want == "ack") {
				t.Fatalf(
					"outcome = %q, stored = %d, want %q",
					outcome,
					len(directory.stored),
					tc.want,
				)
			}
		})
	}
}

func TestEmptyRenderPreservesStoredTextAndRetriesLookupErrors(t *testing.T) {
	const normalized = "https://example.org/normalized"
	const canonical = "https://example.org/canonical"
	for _, tc := range []struct {
		name       string
		previous   documentstore.Document
		found      bool
		err        error
		normalized string
		wantLookup string
		want       string
	}{
		{"new page", documentstore.Document{}, false, nil, normalized, normalized, "ack"},
		{"metadata replacement", documentstore.Document{Title: "Old"}, true, nil, normalized, normalized, "ack"},
		{"symbol replacement", documentstore.Document{ExtractedText: "... !!!"}, true, nil, normalized, normalized, "ack"},
		{"text replacement", documentstore.Document{ExtractedText: "Useful text"}, true, nil, normalized, normalized, "empty"},
		{"number replacement", documentstore.Document{ExtractedText: "42"}, true, nil, normalized, normalized, "empty"},
		{"canonical identity", documentstore.Document{ExtractedText: "Useful text"}, true, nil, "", canonical, "empty"},
		{"lookup error", documentstore.Document{}, false, errors.New("lookup failed"), normalized, normalized, "nak"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			directory := &qualityDirectory{previous: tc.previous, found: tc.found, err: tc.err}
			observer := &qualityObserver{}
			consumer := newQualityConsumer(directory, observer)
			document := yagocrawlcontract.DocumentIngest{
				NormalizedURL: tc.normalized,
				CanonicalURL:  canonical,
				Title:         "New",
			}
			outcome := ""
			consumer.absorb(t.Context(), qualityDelivery(canonical, document, &outcome))
			if outcome != tc.want || directory.lookup != tc.wantLookup ||
				(len(directory.stored) == 1) != (tc.want == "ack") {
				t.Fatalf(
					"outcome = %q, lookup = %q, stored = %d",
					outcome,
					directory.lookup,
					len(directory.stored),
				)
			}
			if (len(observer.refusals) == 1) != (tc.want == "empty") {
				t.Fatalf("refusals = %v, outcome = %q", observer.refusals, outcome)
			}
		})
	}
}

func TestFullPageReplacesStoredText(t *testing.T) {
	const url = "https://example.org/page"
	directory := &qualityDirectory{
		previous: documentstore.Document{ExtractedText: "Old text"},
		found:    true,
	}
	observer := &qualityObserver{}
	consumer := newQualityConsumer(directory, observer)
	outcome := ""
	consumer.absorb(t.Context(), qualityDelivery(url, yagocrawlcontract.DocumentIngest{
		NormalizedURL: url,
		ExtractedText: "New useful text",
	}, &outcome))
	if outcome != "ack" || len(directory.stored) != 1 ||
		directory.stored[0].ExtractedText != "New useful text" || len(observer.refusals) != 0 {
		t.Fatalf(
			"outcome = %q, stored = %#v, refusals = %v",
			outcome,
			directory.stored,
			observer.refusals,
		)
	}
}

func TestRejectedDocumentEvidenceDoesNotCountAsDemotion(t *testing.T) {
	const technical = "linux kernel driver module compile firmware bootloader chipset router firewall gateway payload buffer register opcode syscall mmap vector matrix tensor"
	for _, rejected := range []bool{false, true} {
		t.Run(map[bool]string{false: "stored", true: "refused"}[rejected], func(t *testing.T) {
			directory := &qualityDirectory{}
			if rejected {
				directory.receipt.Rejected = 1
			}
			observer := &qualityObserver{}
			consumer := newQualityConsumer(directory, observer)
			outcome := ""
			url := "https://example.org/page"
			consumer.absorb(
				t.Context(),
				qualityDelivery(
					url,
					yagocrawlcontract.DocumentIngest{NormalizedURL: url, ExtractedText: technical},
					&outcome,
				),
			)
			want := []string{"function-words"}
			if rejected {
				want = nil
			}
			if outcome != "ack" || !reflect.DeepEqual(observer.demotions, want) {
				t.Fatalf("outcome = %q, demotions = %v, want %v", outcome, observer.demotions, want)
			}
		})
	}
}

func TestGroupedRejectedDocumentEvidenceKeepsOnlyCommittedPages(t *testing.T) {
	first := yagocrawlcontract.DocumentIngest{
		NormalizedURL: "https://example.org/first",
		ExtractedText: "linux kernel driver module compile firmware bootloader chipset router firewall gateway payload buffer register opcode syscall mmap vector matrix tensor",
	}
	second := yagocrawlcontract.DocumentIngest{
		CanonicalURL:  "https://example.org/second",
		ExtractedText: "the and in of Alpha, alpha! beta gamma delta epsilon zeta eta theta iota kappa lambda #tag ## … ...",
	}
	third := yagocrawlcontract.DocumentIngest{
		NormalizedURL: "https://example.org/third",
		ExtractedText: "the copper valve is open at night engineers inspect pressure gauges before maintenance begins on the western plant the copper valve is open",
	}
	for _, tc := range []struct {
		name    string
		receipt documentstore.Receipt
		want    []string
	}{
		{"all committed", documentstore.Receipt{}, []string{"function-words", "symbols", "repetition"}},
		{"third refused", documentstore.Receipt{
			Rejected: 1,
			CommittedDocuments: []documentstore.Document{
				{NormalizedURL: first.NormalizedURL},
				{NormalizedURL: second.CanonicalURL},
			},
		}, []string{"function-words", "symbols"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			directory := &qualityDirectory{receipt: tc.receipt}
			observer := &qualityObserver{}
			consumer := newQualityConsumer(directory, observer)
			var outcomes [3]string
			consumer.absorbGroup(t.Context(), []IngestDelivery{
				qualityDelivery(first.NormalizedURL, first, &outcomes[0]),
				qualityDelivery(second.CanonicalURL, second, &outcomes[1]),
				qualityDelivery(third.NormalizedURL, third, &outcomes[2]),
			})
			if outcomes != [3]string{"ack", "ack", "ack"} ||
				!reflect.DeepEqual(observer.demotions, tc.want) {
				t.Fatalf(
					"outcomes = %v, demotions = %v, want %v",
					outcomes,
					observer.demotions,
					tc.want,
				)
			}
		})
	}
}

func TestGroupedRejectedEvidenceUsesStorageIdentity(t *testing.T) {
	const technical = "linux kernel driver module compile firmware bootloader chipset router firewall gateway payload buffer register opcode syscall mmap vector matrix tensor"
	const normalized = "https://example.org/normalized"
	const canonical = "https://example.org/canonical"
	for _, tc := range []struct {
		name      string
		committed []documentstore.Document
		want      []string
	}{
		{"normalized rejected", []documentstore.Document{{NormalizedURL: canonical}}, []string{"symbols"}},
		{"canonical rejected", []documentstore.Document{{NormalizedURL: normalized}}, []string{"function-words"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			directory := &qualityDirectory{receipt: documentstore.Receipt{
				Rejected: 1, CommittedDocuments: tc.committed,
			}}
			observer := &qualityObserver{}
			consumer := newQualityConsumer(directory, observer)
			var firstOutcome, secondOutcome string
			first := yagocrawlcontract.DocumentIngest{
				NormalizedURL: normalized, CanonicalURL: canonical, ExtractedText: technical,
			}
			second := yagocrawlcontract.DocumentIngest{
				CanonicalURL:  canonical,
				ExtractedText: "the and in of Alpha, alpha! beta gamma delta epsilon zeta eta theta iota kappa lambda #tag ## … ...",
			}
			consumer.absorbGroup(t.Context(), []IngestDelivery{
				qualityDelivery(normalized, first, &firstOutcome),
				qualityDelivery(canonical, second, &secondOutcome),
			})
			if firstOutcome != "ack" || secondOutcome != "ack" ||
				!reflect.DeepEqual(observer.demotions, tc.want) {
				t.Fatalf(
					"outcomes=%q,%q demotions=%v want=%v",
					firstOutcome,
					secondOutcome,
					observer.demotions,
					tc.want,
				)
			}
		})
	}
}

func TestGroupedEmptyRenderDoesNotReplaceDifferentDocument(t *testing.T) {
	const source = "https://example.org/source"
	const previous = "https://example.org/previous"
	const redirected = "https://example.org/redirected"
	directory := &qualityDirectory{}
	observer := &qualityObserver{}
	consumer := newQualityConsumer(directory, observer)
	fullOutcome, emptyOutcome := "", ""
	full := qualityDelivery(source, yagocrawlcontract.DocumentIngest{
		NormalizedURL: previous,
		ExtractedText: "Useful text",
	}, &fullOutcome)
	empty := qualityDelivery(source, yagocrawlcontract.DocumentIngest{
		NormalizedURL: redirected,
		Title:         "New destination",
	}, &emptyOutcome)
	empty.Batch.ObservedAt = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	consumer.absorbGroup(t.Context(), []IngestDelivery{full, empty})
	if fullOutcome != "ack" || emptyOutcome != "ack" || len(directory.stored) != 2 ||
		directory.stored[1].NormalizedURL != redirected || len(observer.refusals) != 0 {
		t.Fatalf("full = %q, empty = %q, stored = %#v, refusals = %v",
			fullOutcome, emptyOutcome, directory.stored, observer.refusals)
	}
}

func TestGroupedEmptyWebPageDoesNotPreserveEmptyNonWebDocument(t *testing.T) {
	const url = "https://example.org/page"
	for _, nonWebFirst := range []bool{false, true} {
		t.Run(
			map[bool]string{false: "web first", true: "non-web first"}[nonWebFirst],
			func(t *testing.T) {
				directory := &qualityDirectory{}
				observer := &qualityObserver{}
				consumer := newQualityConsumer(directory, observer)
				nonWebOutcome, webOutcome := "", ""
				nonWeb := qualityDelivery(url, yagocrawlcontract.DocumentIngest{
					NormalizedURL: url,
					ContentType:   "application/pdf",
					Title:         "Old document metadata",
				}, &nonWebOutcome)
				web := qualityDelivery(url, yagocrawlcontract.DocumentIngest{
					NormalizedURL: url,
					ContentType:   "text/html",
					Title:         "New page metadata",
				}, &webOutcome)
				web.Batch.ObservedAt = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
				group := []IngestDelivery{web, nonWeb}
				if nonWebFirst {
					group = []IngestDelivery{nonWeb, web}
				}
				consumer.absorbGroup(t.Context(), group)
				if nonWebOutcome != "ack" || webOutcome != "ack" || len(directory.stored) != 2 ||
					directory.stored[1].Title != "New page metadata" || len(observer.refusals) != 0 {
					t.Fatalf("non-web = %q, web = %q, stored = %#v, refusals = %v",
						nonWebOutcome, webOutcome, directory.stored, observer.refusals)
				}
			},
		)
	}
}

func TestGroupedSettlementsReturnFirstErrorAndSettleAll(t *testing.T) {
	firstError := errors.New("first settlement failed")
	secondError := errors.New("second settlement failed")
	var settled []string
	delivery := func(name string, err error) IngestDelivery {
		return IngestDelivery{
			Batch: yagocrawlcontract.IngestBatch{SourceURL: "https://example.org/page"},
			Ack: func(context.Context) error {
				settled = append(settled, name)
				return err
			},
		}
	}
	group := coalesceIngestDeliveries([]IngestDelivery{
		delivery("first", firstError),
		delivery("second", secondError),
	})
	if len(group) != 1 {
		t.Fatalf("groups = %d, want 1", len(group))
	}
	if err := group[0].Ack(t.Context()); !errors.Is(err, firstError) {
		t.Fatalf("settlement error = %v, want %v", err, firstError)
	}
	if !reflect.DeepEqual(settled, []string{"first", "second"}) {
		t.Fatalf("settled = %v", settled)
	}
}

func TestGroupedEmptyRenderSettlesAfterFullPage(t *testing.T) {
	const url = "https://example.org/page"
	for _, tc := range []struct {
		name       string
		emptyFirst bool
		failStore  bool
	}{
		{"full first", false, false},
		{"empty first", true, false},
		{"full first, storage failure", false, true},
		{"empty first, storage failure", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			directory := &qualityDirectory{}
			if tc.failStore {
				directory.storeErr = errors.New("test storage failure")
			}
			observer := &qualityObserver{}
			consumer := newQualityConsumer(directory, observer)
			fullOutcome, emptyOutcome := "", ""
			full := qualityDelivery(url, yagocrawlcontract.DocumentIngest{
				NormalizedURL: url,
				ExtractedText: "Useful text",
			}, &fullOutcome)
			empty := qualityDelivery(url, yagocrawlcontract.DocumentIngest{
				NormalizedURL: url,
				Title:         "Empty render",
			}, &emptyOutcome)
			group := []IngestDelivery{full, empty}
			if tc.emptyFirst {
				group = []IngestDelivery{empty, full}
			}
			consumer.absorbGroup(t.Context(), group)
			wantFull, wantEmpty := "ack", "empty"
			wantRefusals := []string{"empty"}
			if tc.failStore {
				wantFull, wantEmpty, wantRefusals = "nak", "nak", nil
			}
			if fullOutcome != wantFull || emptyOutcome != wantEmpty || len(directory.stored) != 1 ||
				directory.stored[0].ExtractedText != "Useful text" ||
				!reflect.DeepEqual(observer.refusals, wantRefusals) {
				t.Fatalf("full = %q, empty = %q, stored = %#v, refusals = %v",
					fullOutcome, emptyOutcome, directory.stored, observer.refusals)
			}
		})
	}
}

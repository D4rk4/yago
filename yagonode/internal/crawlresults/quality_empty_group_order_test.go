package crawlresults

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/memvault"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
)

const emptyGroupURL = "https://example.org/instrument"

func emptyGroupBatch(
	id string,
	at time.Time,
	text, title string,
	removed bool,
) yagocrawlcontract.IngestBatch {
	batch := yagocrawlcontract.IngestBatch{
		SourceURL: emptyGroupURL, ObservationID: id, ObservedAt: at, Removed: removed,
	}
	if !removed {
		batch.Document = yagocrawlcontract.DocumentIngest{
			NormalizedURL: emptyGroupURL, ContentType: "text/html", Title: title,
			ExtractedText: text, ContentHash: id, FetchedAt: at,
		}
	}
	return batch
}

func emptyGroupDelivery(
	batch yagocrawlcontract.IngestBatch,
	outcomes map[string][]string,
) IngestDelivery {
	return IngestDelivery{
		Batch: batch,
		Ack: func(context.Context) error {
			outcomes[batch.ObservationID] = append(outcomes[batch.ObservationID], "ack")
			return nil
		},
		Nak: func(context.Context) error {
			outcomes[batch.ObservationID] = append(outcomes[batch.ObservationID], "nak")
			return nil
		},
		Reject: func(_ context.Context, rule string) error {
			outcomes[batch.ObservationID] = append(outcomes[batch.ObservationID], "reject:"+rule)
			return nil
		},
	}
}

type emptyGroupPurger struct {
	directory documentstore.DocumentEvictor
	calls     int
}

func (*emptyGroupPurger) Purge(context.Context, []yagomodel.Hash) error {
	return errors.New("unexpected hash purge")
}

func (p *emptyGroupPurger) PurgeResolved(
	ctx context.Context,
	urls []string,
	_ []yagomodel.Hash,
) error {
	p.calls++
	for _, url := range urls {
		if _, err := p.directory.Delete(ctx, url); err != nil {
			return fmt.Errorf("delete document: %w", err)
		}
	}
	return nil
}

func openEmptyGroupConsumer(
	t *testing.T,
) (*IngestConsumer, documentstore.DocumentDirectory, *qualityObserver, *emptyGroupPurger) {
	t.Helper()
	vault, err := memvault.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = vault.Close() })
	directory, receiver, err := documentstore.Open(vault)
	if err != nil {
		t.Fatal(err)
	}
	history, err := OpenURLObservationHistory(vault)
	if err != nil {
		t.Fatal(err)
	}
	observer := &qualityObserver{}
	consumer := newQualityConsumer(receiver, observer)
	consumer.OrderObservations(history)
	purger := &emptyGroupPurger{directory: directory.(documentstore.DocumentEvictor)}
	consumer.PurgeURLs(purger)
	return consumer, directory, observer, purger
}

func TestEmptyIntakeGroupHasNoEffect(t *testing.T) {
	consumer, directory, observer, purger := openEmptyGroupConsumer(t)
	consumer.absorbGroup(t.Context(), nil)
	count, err := directory.Count(t.Context())
	if err != nil || count != 0 || len(observer.refusals) != 0 || purger.calls != 0 {
		t.Fatalf(
			"count=%d error=%v refusals=%v purges=%d",
			count,
			err,
			observer.refusals,
			purger.calls,
		)
	}
}

func TestEmptyRenderRemovalObservationOrders(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	orders := [][]string{
		{"full", "removed", "empty"},
		{"full", "empty", "removed"},
		{"removed", "full", "empty"},
		{"removed", "empty", "full"},
		{"empty", "full", "removed"},
		{"empty", "removed", "full"},
	}
	for _, removalLast := range []bool{false, true} {
		for _, order := range orders {
			t.Run(fmt.Sprintf("removalLast=%t/%v", removalLast, order), func(t *testing.T) {
				consumer, directory, observer, purger := openEmptyGroupConsumer(t)
				emptyAt, removedAt := at.Add(2*time.Hour), at.Add(time.Hour)
				if removalLast {
					emptyAt, removedAt = removedAt, emptyAt
				}
				batches := map[string]yagocrawlcontract.IngestBatch{
					"full": emptyGroupBatch(
						"full",
						at,
						"The sensor records pressure.",
						"Full",
						false,
					),
					"removed": emptyGroupBatch("removed", removedAt, "", "", true),
					"empty":   emptyGroupBatch("empty", emptyAt, "", "Empty", false),
				}
				outcomes := map[string][]string{}
				var deliveries []IngestDelivery
				for _, id := range order {
					deliveries = append(deliveries, emptyGroupDelivery(batches[id], outcomes))
				}
				consumer.absorbGroup(t.Context(), deliveries)
				document, found, err := directory.Document(t.Context(), emptyGroupURL)
				want := map[string][]string{"full": {"ack"}, "removed": {"ack"}, "empty": {"ack"}}
				if err != nil || found == removalLast || document.ExtractedText != "" ||
					purger.calls != 1 || !reflect.DeepEqual(outcomes, want) || len(observer.refusals) != 0 {
					t.Fatalf(
						"found=%t text=%q error=%v purges=%d outcomes=%v refusals=%v",
						found,
						document.ExtractedText,
						err,
						purger.calls,
						outcomes,
						observer.refusals,
					)
				}
			})
		}
	}
}

func TestEmptyRendersStraddlingFullObservation(t *testing.T) {
	for _, emptyFirst := range []bool{false, true} {
		for _, grouped := range []bool{false, true} {
			t.Run(fmt.Sprintf("emptyFirst=%t/grouped=%t", emptyFirst, grouped), func(t *testing.T) {
				checkEmptyRendersStraddlingFull(t, emptyFirst, grouped)
			})
		}
	}
}

func checkEmptyRendersStraddlingFull(t *testing.T, emptyFirst, grouped bool) {
	t.Helper()
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	consumer, directory, observer, _ := openEmptyGroupConsumer(t)
	outcomes := map[string][]string{}
	full := emptyGroupBatch("full", at, "The sensor records pressure.", "Full", false)
	older := emptyGroupBatch("older", at.Add(-time.Hour), "", "Older", false)
	newer := emptyGroupBatch("newer", at.Add(time.Hour), "", "Newer", false)
	deliveries := []IngestDelivery{
		emptyGroupDelivery(older, outcomes), emptyGroupDelivery(newer, outcomes),
	}
	if emptyFirst {
		deliveries[0], deliveries[1] = deliveries[1], deliveries[0]
	}
	if grouped {
		deliveries = append(deliveries, emptyGroupDelivery(full, outcomes))
		if !emptyFirst {
			deliveries[0], deliveries[2] = deliveries[2], deliveries[0]
		}
	} else {
		consumer.absorb(t.Context(), emptyGroupDelivery(full, outcomes))
	}
	consumer.absorbGroup(t.Context(), deliveries)
	document, found, err := directory.Document(t.Context(), emptyGroupURL)
	want := map[string][]string{
		"full": {"ack"}, "older": {"ack"}, "newer": {"reject:empty"},
	}
	if err != nil || !found || document.ExtractedText != full.Document.ExtractedText ||
		!reflect.DeepEqual(
			outcomes,
			want,
		) || !reflect.DeepEqual(observer.refusals, []string{"empty"}) {
		t.Fatalf("document=%+v found=%t error=%v outcomes=%v refusals=%v",
			document, found, err, outcomes, observer.refusals)
	}
}

func TestRegularGroupCoalescesBeforeConflictingObservation(t *testing.T) {
	for _, mixed := range []bool{false, true} {
		t.Run(fmt.Sprintf("mixed=%t", mixed), func(t *testing.T) {
			consumer, directory, observer, _ := openEmptyGroupConsumer(t)
			at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			previous := emptyGroupBatch(
				"previous",
				at,
				"The sensor records pressure.",
				"Previous",
				false,
			)
			consumer.absorb(t.Context(), emptyGroupDelivery(previous, map[string][]string{}))
			conflict := emptyGroupBatch("previous", at, "Different prior text.", "Conflict", false)
			newer := emptyGroupBatch(
				"newer",
				at.Add(time.Hour),
				"The sensor records temperature.",
				"Newer",
				false,
			)
			outcomes := map[string][]string{}
			deliveries := []IngestDelivery{
				emptyGroupDelivery(conflict, outcomes), emptyGroupDelivery(newer, outcomes),
			}
			want := map[string][]string{"previous": {"ack"}, "newer": {"ack"}}
			if mixed {
				empty := emptyGroupBatch("empty", at.Add(2*time.Hour), "", "Empty", false)
				empty.SourceURL = "https://example.org/other"
				empty.Document.NormalizedURL = empty.SourceURL
				deliveries = append(deliveries, emptyGroupDelivery(empty, outcomes))
				want["empty"] = []string{"ack"}
			}
			consumer.absorbGroup(t.Context(), deliveries)
			document, found, err := directory.Document(t.Context(), emptyGroupURL)
			if err != nil || !found || document.ExtractedText != newer.Document.ExtractedText ||
				!reflect.DeepEqual(outcomes, want) || len(observer.refusals) != 0 {
				t.Fatalf("document=%+v found=%t error=%v outcomes=%v refusals=%v",
					document, found, err, outcomes, observer.refusals)
			}
		})
	}
}

type differentDestinationState struct {
	full, empty documentstore.Document
	outcomes    map[string][]string
	refusals    []string
	results     []string
}

func differentDestinationIntake(t *testing.T, grouped, emptyFirst bool) differentDestinationState {
	t.Helper()
	consumer, directory, observer, _ := openEmptyGroupConsumer(t)
	index, err := searchindex.NewBleveDiskIndex(
		t.Context(),
		filepath.Join(t.TempDir(), "bleve"),
		directory,
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	consumer.index = index
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	full := emptyGroupBatch("full", at, "The sensor records pressure.", "Full", false)
	full.Document.NormalizedURL = "https://example.org/first-destination"
	empty := emptyGroupBatch("empty", at.Add(time.Hour), "", "Empty", false)
	empty.Document.NormalizedURL = "https://example.org/second-destination"
	outcomes := map[string][]string{}
	deliveries := []IngestDelivery{
		emptyGroupDelivery(full, outcomes),
		emptyGroupDelivery(empty, outcomes),
	}
	if grouped {
		if emptyFirst {
			deliveries[0], deliveries[1] = deliveries[1], deliveries[0]
		}
		consumer.absorbGroup(t.Context(), deliveries)
	} else {
		consumer.absorbGroup(t.Context(), deliveries[:1])
		consumer.absorbGroup(t.Context(), deliveries[1:])
	}
	first, found, err := directory.Document(t.Context(), full.Document.NormalizedURL)
	if err != nil || !found || first.ExtractedText != full.Document.ExtractedText {
		t.Fatalf("full document=%+v found=%t error=%v", first, found, err)
	}
	second, found, err := directory.Document(t.Context(), empty.Document.NormalizedURL)
	if err != nil || !found || second.Title != empty.Document.Title {
		t.Fatalf("empty document=%+v found=%t error=%v", second, found, err)
	}
	result, err := index.Search(
		t.Context(),
		searchindex.SearchRequest{Query: "pressure", MaxResults: 10},
	)
	if err != nil || len(result.Results) != 1 ||
		result.Results[0].URL != full.Document.NormalizedURL {
		t.Fatalf("search results=%+v error=%v", result.Results, err)
	}
	return differentDestinationState{
		full:     first,
		empty:    second,
		outcomes: outcomes,
		refusals: observer.refusals,
		results:  []string{result.Results[0].URL},
	}
}

func TestEmptyRenderDifferentDestinationMatchesSequentialIntake(t *testing.T) {
	sequential := differentDestinationIntake(t, false, false)
	for _, emptyFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("emptyFirst=%t", emptyFirst), func(t *testing.T) {
			grouped := differentDestinationIntake(t, true, emptyFirst)
			if !reflect.DeepEqual(grouped, sequential) {
				t.Fatalf("grouped=%+v sequential=%+v", grouped, sequential)
			}
		})
	}
}

func preparePreviousEmptyGroupDocument(
	t *testing.T,
	consumer *IngestConsumer,
	outcomes map[string][]string,
	at time.Time,
	previous string,
) {
	t.Helper()
	if previous == "none" {
		return
	}
	text := ""
	if previous == "text" {
		text = "The previous sensor records temperature."
	}
	old := emptyGroupBatch("old", at.Add(-time.Hour), text, "Previous", false)
	consumer.absorb(t.Context(), emptyGroupDelivery(old, outcomes))
}

func TestEmptyRenderDifferentSourcesShareDocument(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, previous := range []string{"none", "text", "metadata"} {
		for _, emptyFirst := range []bool{false, true} {
			t.Run(
				fmt.Sprintf("previous=%s/emptyFirst=%t", previous, emptyFirst),
				func(t *testing.T) {
					consumer, directory, observer, _ := openEmptyGroupConsumer(t)
					outcomes := map[string][]string{}
					preparePreviousEmptyGroupDocument(t, consumer, outcomes, at, previous)
					full := emptyGroupBatch(
						"full",
						at,
						"The sensor records pressure.",
						"Full",
						false,
					)
					empty := emptyGroupBatch("empty", at.Add(time.Hour), "", "Empty", false)
					empty.SourceURL = "https://example.org/other-source"
					deliveries := []IngestDelivery{
						emptyGroupDelivery(full, outcomes),
						emptyGroupDelivery(empty, outcomes),
					}
					if emptyFirst {
						deliveries[0], deliveries[1] = deliveries[1], deliveries[0]
					}
					consumer.absorbGroup(t.Context(), deliveries)
					document, found, err := directory.Document(t.Context(), emptyGroupURL)
					if err != nil || !found ||
						document.ExtractedText != full.Document.ExtractedText ||
						!reflect.DeepEqual(outcomes["full"], []string{"ack"}) ||
						!reflect.DeepEqual(outcomes["empty"], []string{"reject:empty"}) ||
						!reflect.DeepEqual(observer.refusals, []string{"empty"}) {
						t.Fatalf("found=%t text=%q error=%v outcomes=%v refusals=%v",
							found, document.ExtractedText, err, outcomes, observer.refusals)
					}
				},
			)
		}
	}
}

type emptyGroupFailingReceiver struct {
	directory documentstore.DocumentDirectory
	receiver  documentstore.DocumentReceiver
	failure   string
	calls     int
}

func (r *emptyGroupFailingReceiver) Receive(
	ctx context.Context,
	documents []documentstore.Document,
) (documentstore.Receipt, error) {
	r.calls++
	if r.calls == 1 {
		switch r.failure {
		case "rejected":
			return documentstore.Receipt{Rejected: len(documents)}, nil
		case "busy":
			return documentstore.Receipt{Busy: true}, nil
		case "error":
			return documentstore.Receipt{}, errors.New("test document failure")
		}
	}
	receipt, err := r.receiver.Receive(ctx, documents)
	if err != nil {
		return receipt, fmt.Errorf("receive documents: %w", err)
	}
	return receipt, nil
}

func (r *emptyGroupFailingReceiver) Document(
	ctx context.Context,
	url string,
) (documentstore.Document, bool, error) {
	document, found, err := r.directory.Document(ctx, url)
	if err != nil {
		return document, found, fmt.Errorf("read document: %w", err)
	}
	return document, found, nil
}

func (r *emptyGroupFailingReceiver) Count(ctx context.Context) (int, error) {
	total, err := r.directory.Count(ctx)
	if err != nil {
		return total, fmt.Errorf("count documents: %w", err)
	}
	return total, nil
}

type emptyGroupGrowthFailure struct{}

func (emptyGroupGrowthFailure) CheckGrowth() error { return errors.New("test storage pressure") }

type emptyGroupLineageFailure struct{}

func (emptyGroupLineageFailure) ReserveDocumentLineages(
	context.Context,
	[]string,
) (documentstore.DocumentLineageReservation, error) {
	return nil, errors.New("test lineage failure")
}

func (emptyGroupLineageFailure) ReleaseDocumentLineages(documentstore.DocumentLineageReservation) {}

type emptyGroupOwnershipFailure struct{}

func (emptyGroupOwnershipFailure) OwnsProfile(context.Context, string) (bool, error) {
	return false, errors.New("test ownership failure")
}

func configureEmptyGroupFailure(
	consumer *IngestConsumer,
	delivery *IngestDelivery,
	failure string,
) {
	switch failure {
	case "growth":
		consumer.growthAdmission = emptyGroupGrowthFailure{}
	case "lineage":
		consumer.lineages = emptyGroupLineageFailure{}
	case "ownership":
		consumer.owner = emptyGroupOwnershipFailure{}
	case "lease":
		delivery.ValidateMutation = func(context.Context) error { return ErrLeaseLost }
		delivery.LeaseLost = delivery.Nak
	}
}

func TestEmptyRenderRetriesAfterFirstGroupFails(t *testing.T) {
	for _, failure := range []string{"busy", "error", "growth", "lineage", "ownership", "lease"} {
		t.Run(failure, func(t *testing.T) {
			consumer, directory, observer, _ := openEmptyGroupConsumer(t)
			receiver := &emptyGroupFailingReceiver{
				directory: directory,
				receiver:  consumer.documents,
				failure:   failure,
			}
			consumer.documents = receiver
			consumer.lineages = nil
			at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			full := emptyGroupBatch("full", at, "The sensor records pressure.", "Full", false)
			empty := emptyGroupBatch("empty", at.Add(time.Hour), "", "Empty", false)
			outcomes := map[string][]string{}
			fullDelivery := emptyGroupDelivery(full, outcomes)
			configureEmptyGroupFailure(consumer, &fullDelivery, failure)
			consumer.absorbGroup(t.Context(), []IngestDelivery{
				fullDelivery, emptyGroupDelivery(empty, outcomes),
			})
			wantCalls := 1
			if failure == "growth" || failure == "lineage" || failure == "ownership" ||
				failure == "lease" {
				wantCalls = 0
			}
			if !reflect.DeepEqual(
				outcomes,
				map[string][]string{"full": {"nak"}, "empty": {"nak"}},
			) ||
				len(observer.refusals) != 0 ||
				receiver.calls != wantCalls {
				t.Fatalf(
					"first outcomes=%v refusals=%v calls=%d",
					outcomes,
					observer.refusals,
					receiver.calls,
				)
			}
			consumer.growthAdmission = nil
			consumer.lineages = nil
			consumer.owner = allowAllOwnership{}
			consumer.absorbGroup(t.Context(), []IngestDelivery{emptyGroupDelivery(empty, outcomes)})
			document, found, err := directory.Document(t.Context(), emptyGroupURL)
			if err != nil || !found || document.Title != "Empty" ||
				!reflect.DeepEqual(
					outcomes["empty"],
					[]string{"nak", "ack"},
				) || receiver.calls != wantCalls+1 {
				t.Fatalf("retry document=%+v found=%t error=%v outcomes=%v calls=%d",
					document, found, err, outcomes, receiver.calls)
			}
		})
	}
}

func TestGroupedAdmissionRejectsUnownedAndInvalidRedirects(t *testing.T) {
	consumer, directory, _, _ := openEmptyGroupConsumer(t)
	consumer.owner = groupedAdmissionOwnership{}
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	outcomes := map[string][]string{}
	accepted := emptyGroupBatch("accepted", at, "The sensor records pressure.", "Accepted", false)
	rejected := emptyGroupBatch("rejected", at, "The sensor records pressure.", "Rejected", false)
	rejected.SourceURL = "https://example.org/rejected"
	rejected.Document.NormalizedURL = rejected.SourceURL
	rejected.ProfileHandle = "unowned"
	redirect := emptyGroupBatch("redirect", at, "The sensor records pressure.", "Redirect", false)
	redirect.SourceURL = "https://example.org/redirect"
	redirect.Document.NormalizedURL = redirect.SourceURL
	redirect.RedirectSourceURL = "https://example.org/" + strings.Repeat(
		"x",
		yagomodel.MaximumURLIdentityBytes,
	)
	consumer.absorbGroup(t.Context(), []IngestDelivery{
		emptyGroupDelivery(accepted, outcomes),
		emptyGroupDelivery(rejected, outcomes),
		emptyGroupDelivery(redirect, outcomes),
	})
	count, err := directory.Count(t.Context())
	want := map[string][]string{"accepted": {"ack"}, "rejected": {"ack"}, "redirect": {"nak"}}
	if err != nil || count != 1 || !reflect.DeepEqual(outcomes, want) {
		t.Fatalf("documents=%d error=%v outcomes=%v", count, err, outcomes)
	}
}

type groupedAdmissionOwnership struct{}

func (groupedAdmissionOwnership) OwnsProfile(_ context.Context, profile string) (bool, error) {
	return profile != "unowned", nil
}

func TestEmptyRenderGrowthFailureStopsBeforeLineageReservation(t *testing.T) {
	for _, pressured := range []bool{false, true} {
		t.Run(fmt.Sprintf("pressured=%t", pressured), func(t *testing.T) {
			consumer, directory, _, _ := openEmptyGroupConsumer(t)
			lineages := &failingIngestDocumentLineages{}
			consumer.lineages = lineages
			if pressured {
				consumer.growthAdmission = emptyGroupGrowthFailure{}
			}
			at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			outcomes := map[string][]string{}
			first := emptyGroupBatch("first", at, "The sensor records pressure.", "First", false)
			second := emptyGroupBatch(
				"second",
				at,
				"The sensor records temperature.",
				"Second",
				false,
			)
			second.SourceURL = "https://example.org/second"
			second.Document.NormalizedURL = second.SourceURL
			empty := emptyGroupBatch("empty", at.Add(time.Hour), "", "Empty", false)
			consumer.absorbGroup(t.Context(), []IngestDelivery{
				emptyGroupDelivery(first, outcomes),
				emptyGroupDelivery(second, outcomes),
				emptyGroupDelivery(empty, outcomes),
			})
			wantReserves := 2
			want := map[string][]string{
				"first": {"ack"}, "second": {"ack"}, "empty": {"reject:empty"},
			}
			if pressured {
				wantReserves = 0
				want = map[string][]string{"first": {"nak"}, "second": {"nak"}, "empty": {"nak"}}
			}
			count, err := directory.Count(t.Context())
			if err != nil || lineages.reserves != wantReserves ||
				!reflect.DeepEqual(outcomes, want) || (count == 0) != pressured {
				t.Fatalf("reserves=%d documents=%d error=%v outcomes=%v",
					lineages.reserves, count, err, outcomes)
			}
		})
	}
}

func TestEmptyRenderFollowsReceiverRejection(t *testing.T) {
	consumer, directory, observer, _ := openEmptyGroupConsumer(t)
	receiver := &emptyGroupFailingReceiver{
		directory: directory,
		receiver:  consumer.documents,
		failure:   "rejected",
	}
	consumer.documents = receiver
	consumer.lineages = nil
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	full := emptyGroupBatch("full", at, "The sensor records pressure.", "Full", false)
	empty := emptyGroupBatch("empty", at.Add(time.Hour), "", "Empty", false)
	outcomes := map[string][]string{}
	consumer.absorbGroup(t.Context(), []IngestDelivery{
		emptyGroupDelivery(empty, outcomes), emptyGroupDelivery(full, outcomes),
	})
	document, found, err := directory.Document(t.Context(), emptyGroupURL)
	if err != nil || !found || document.Title != "Empty" || receiver.calls != 2 ||
		len(observer.refusals) != 0 ||
		!reflect.DeepEqual(outcomes, map[string][]string{"full": {"ack"}, "empty": {"ack"}}) {
		t.Fatalf("document=%+v found=%t error=%v outcomes=%v refusals=%v calls=%d",
			document, found, err, outcomes, observer.refusals, receiver.calls)
	}
}

func TestEmptyRenderFollowsGroupedPartialReceipt(t *testing.T) {
	const technical = "linux kernel driver module compile firmware bootloader chipset router firewall gateway payload buffer register opcode syscall mmap vector matrix tensor"
	const firstURL = "https://example.org/first"
	const secondURL = "https://example.org/second"
	directory := &qualityDirectory{receipt: documentstore.Receipt{
		Rejected: 1, CommittedDocuments: []documentstore.Document{{NormalizedURL: firstURL}},
	}}
	observer := &qualityObserver{}
	consumer := newQualityConsumer(directory, observer)
	var firstOutcome, secondOutcome, emptyOutcome string
	first := qualityDelivery(
		firstURL,
		yagocrawlcontract.DocumentIngest{NormalizedURL: firstURL, ExtractedText: technical},
		&firstOutcome,
	)
	second := qualityDelivery(
		secondURL,
		yagocrawlcontract.DocumentIngest{NormalizedURL: secondURL, ExtractedText: technical},
		&secondOutcome,
	)
	empty := qualityDelivery(
		secondURL,
		yagocrawlcontract.DocumentIngest{NormalizedURL: secondURL, Title: "Empty"},
		&emptyOutcome,
	)
	consumer.absorbGroup(t.Context(), []IngestDelivery{first, empty, second})
	if firstOutcome != "ack" || secondOutcome != "ack" || emptyOutcome != "ack" ||
		!reflect.DeepEqual(
			observer.demotions,
			[]string{"function-words"},
		) || len(observer.refusals) != 0 ||
		len(directory.stored) != 3 || directory.stored[2].Title != "Empty" {
		t.Fatalf(
			"outcomes=%q,%q,%q demotions=%v refusals=%v stored=%+v",
			firstOutcome,
			secondOutcome,
			emptyOutcome,
			observer.demotions,
			observer.refusals,
			directory.stored,
		)
	}
}

func TestEmptyRenderGroupsStoreAndSettleAll(t *testing.T) {
	for _, total := range []int{1, 3} {
		t.Run(fmt.Sprintf("pages=%d", total), func(t *testing.T) {
			consumer, directory, observer, _ := openEmptyGroupConsumer(t)
			receiver := &emptyGroupFailingReceiver{
				directory: directory,
				receiver:  consumer.documents,
			}
			consumer.documents = receiver
			consumer.lineages = nil
			at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			outcomes := map[string][]string{}
			deliveries := make([]IngestDelivery, 0, total)
			for index := range total {
				id := fmt.Sprintf("empty-%d", index)
				batch := emptyGroupBatch(id, at, "", id, false)
				batch.SourceURL = "https://example.org/" + id
				batch.Document.NormalizedURL = batch.SourceURL
				deliveries = append(deliveries, emptyGroupDelivery(batch, outcomes))
			}
			consumer.absorbGroup(t.Context(), deliveries)
			for _, delivery := range deliveries {
				document, found, err := directory.Document(t.Context(), delivery.Batch.SourceURL)
				if err != nil || !found || document.Title != delivery.Batch.Document.Title ||
					!reflect.DeepEqual(outcomes[delivery.Batch.ObservationID], []string{"ack"}) {
					t.Fatalf(
						"document=%+v found=%t error=%v outcomes=%v",
						document,
						found,
						err,
						outcomes,
					)
				}
			}
			if receiver.calls != 1 || len(observer.refusals) != 0 {
				t.Fatalf("document writes=%d refusals=%v", receiver.calls, observer.refusals)
			}
		})
	}
}

func TestGroupedRejectionSettlesAllAndKeepsFirstError(t *testing.T) {
	firstError := errors.New("test first rejection failure")
	var outcomes []string
	delivery := func(id string, rejectionError error, fallback bool) IngestDelivery {
		d := IngestDelivery{
			Batch: yagocrawlcontract.IngestBatch{SourceURL: emptyGroupURL},
			Ack: func(context.Context) error {
				outcomes = append(outcomes, id+":ack")
				return nil
			},
		}
		if !fallback {
			d.Reject = func(_ context.Context, rule string) error {
				outcomes = append(outcomes, id+":"+rule)
				return rejectionError
			}
		}
		return d
	}
	group := coalesceIngestDeliveries([]IngestDelivery{
		delivery("first", firstError, false),
		delivery("second", errors.New("test second rejection failure"), false),
		delivery("fallback", nil, true),
	})
	if len(group) != 1 {
		t.Fatalf("groups=%d want=1", len(group))
	}
	if err := group[0].Reject(t.Context(), "empty"); !errors.Is(err, firstError) {
		t.Fatalf("rejection error=%v want=%v", err, firstError)
	}
	if want := []string{
		"first:empty",
		"second:empty",
		"fallback:ack",
	}; !reflect.DeepEqual(
		outcomes,
		want,
	) {
		t.Fatalf("outcomes=%v want=%v", outcomes, want)
	}
}

func TestEmptyRenderGroupSettlesEveryRefusedDelivery(t *testing.T) {
	consumer, directory, observer, _ := openEmptyGroupConsumer(t)
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	outcomes := map[string][]string{}
	full := emptyGroupBatch("full", at, "The sensor records pressure.", "Full", false)
	consumer.absorb(t.Context(), emptyGroupDelivery(full, outcomes))
	first := emptyGroupBatch("first", at.Add(time.Hour), "", "First", false)
	second := emptyGroupBatch("second", at.Add(2*time.Hour), "", "Second", false)
	consumer.absorbGroup(
		t.Context(),
		[]IngestDelivery{emptyGroupDelivery(first, outcomes), emptyGroupDelivery(second, outcomes)},
	)
	document, found, err := directory.Document(t.Context(), emptyGroupURL)
	if err != nil || !found || document.ExtractedText != full.Document.ExtractedText ||
		!reflect.DeepEqual(outcomes["first"], []string{"reject:empty"}) ||
		!reflect.DeepEqual(
			outcomes["second"],
			[]string{"reject:empty"},
		) || len(observer.refusals) == 0 {
		t.Fatalf(
			"document=%+v found=%t error=%v outcomes=%v refusals=%v",
			document,
			found,
			err,
			outcomes,
			observer.refusals,
		)
	}
}

func TestEmptyRenderWaitsForRedirectGroup(t *testing.T) {
	consumer, directory, observer, _ := openEmptyGroupConsumer(t)
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	outcomes := map[string][]string{}
	full := emptyGroupBatch("full", at, "The sensor records pressure.", "Full", false)
	full.RedirectSourceURL = "https://example.org/requested"
	empty := emptyGroupBatch("empty", at.Add(time.Hour), "", "Empty", false)
	consumer.absorbGroup(
		t.Context(),
		[]IngestDelivery{emptyGroupDelivery(empty, outcomes), emptyGroupDelivery(full, outcomes)},
	)
	document, found, err := directory.Document(t.Context(), emptyGroupURL)
	if err != nil || !found || document.ExtractedText != full.Document.ExtractedText ||
		!reflect.DeepEqual(
			outcomes,
			map[string][]string{"full": {"ack"}, "empty": {"reject:empty"}},
		) ||
		!reflect.DeepEqual(observer.refusals, []string{"empty"}) {
		t.Fatalf(
			"document=%+v found=%t error=%v outcomes=%v refusals=%v",
			document,
			found,
			err,
			outcomes,
			observer.refusals,
		)
	}
}

func TestEmptyRenderClassificationDoesNotRepeatTextGate(t *testing.T) {
	consumer, directory, observer, _ := openEmptyGroupConsumer(t)
	calls := map[string]int{}
	consumer.quality = func(text string) string {
		calls[text]++
		if strings.IndexFunc(
			text,
			func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) },
		) < 0 {
			return "empty"
		}
		return ""
	}
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	outcomes := map[string][]string{}
	full := emptyGroupBatch("full", at, "The sensor records pressure.", "Full", false)
	plain := emptyGroupBatch("plain", at, "A second sensor records temperature.", "Plain", false)
	plain.SourceURL = "https://example.org/second"
	plain.Document.NormalizedURL = plain.SourceURL
	empty := emptyGroupBatch("empty", at.Add(time.Hour), "... !!!", "Empty", false)
	empty.SourceURL = "https://example.org/other-source"
	consumer.absorbGroup(t.Context(), []IngestDelivery{
		emptyGroupDelivery(
			full,
			outcomes,
		),
		emptyGroupDelivery(plain, outcomes),
		emptyGroupDelivery(empty, outcomes),
	})
	document, found, err := directory.Document(t.Context(), emptyGroupURL)
	if err != nil || !found || document.ExtractedText != full.Document.ExtractedText ||
		calls[full.Document.ExtractedText] != 1 || calls[plain.Document.ExtractedText] != 1 || calls[empty.Document.ExtractedText] != 1 ||
		!reflect.DeepEqual(
			outcomes["empty"],
			[]string{"reject:empty"},
		) || len(observer.refusals) != 1 {
		t.Fatalf(
			"document=%+v found=%t error=%v calls=%v outcomes=%v refusals=%v",
			document,
			found,
			err,
			calls,
			outcomes,
			observer.refusals,
		)
	}
}

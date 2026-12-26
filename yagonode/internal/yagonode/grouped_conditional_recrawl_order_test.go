package yagonode

import (
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/crawlresults"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/memvault"
	"github.com/D4rk4/yago/yagonode/internal/recrawlfrontier"
)

type groupedConditionalRecrawl struct {
	frontier  *recrawlfrontier.Frontier
	stream    *redirectTestStream
	consumer  *crawlresults.IngestConsumer
	directory documentstore.DocumentDirectory
	profile   yagocrawlcontract.CrawlProfile
	revision  yagocrawlcontract.DocumentRevision
}

func openGroupedConditionalRecrawl(t *testing.T) groupedConditionalRecrawl {
	t.Helper()
	storage, err := memvault.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	frontier, err := recrawlfrontier.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	directory, documents, err := documentstore.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	history, err := crawlresults.OpenURLObservationHistory(storage)
	if err != nil {
		t.Fatal(err)
	}
	profile := yagocrawlcontract.CrawlProfile{Handle: "profile", RecrawlIfOlder: time.Hour}
	if err := frontier.RecordProfile(
		t.Context(),
		profile,
		yagocrawlcontract.CrawlOrderPriorityNormal,
	); err != nil {
		t.Fatal(err)
	}
	stream := &redirectTestStream{out: make(chan crawlresults.IngestDelivery, 2)}
	consumer := crawlresults.NewIngestConsumer(
		stream, documents, documentLineageTestURLReceiver{}, documentLineageTestPostingReceiver{},
	)
	conditional := conditionalRecrawl{frontier: frontier, documents: directory}
	consumer.RecordFetches(newValidatedRecrawlFetchRecorder(conditional))
	consumer.RecordConditionalRecrawl(conditional)
	consumer.OrderObservations(history)
	revision := seedGroupedConditionalSource(t, stream, consumer, frontier, profile)
	return groupedConditionalRecrawl{frontier, stream, consumer, directory, profile, revision}
}

func (g groupedConditionalRecrawl) group(
	t *testing.T, disabled, notModifiedFirst bool,
) (crawlresults.IngestDelivery, chan string) {
	t.Helper()
	const source = "https://example.test/requested"
	settled := make(chan string, 2)
	full := runtimeRedirectBatch(source, "first", conditionalBase.Add(time.Hour))
	full.ProfileHandle = g.profile.Handle
	full.ResponseValidators = firstValidators()
	fullDelivery := redirectSettlingDelivery(full, settled)
	fullDelivery.CrawlProfile = &g.profile
	notModified := groupedNotModifiedDelivery(g.revision, g.profile.Handle, settled)
	notModified.Batch.ObservedAt = conditionalBase.Add(2 * time.Hour)
	profile := g.profile
	if disabled {
		profile.RecrawlIfOlder = 0
	}
	notModified.CrawlProfile = &profile
	if notModifiedFirst {
		g.stream.out <- notModified
		g.stream.out <- fullDelivery
	} else {
		g.stream.out <- fullDelivery
		g.stream.out <- notModified
	}
	stop := runRedirectConsumer(t, g.consumer)
	outcomes := map[string]int{}
	for range 2 {
		outcomes[awaitRedirectSettlement(t, settled)]++
	}
	stop()
	if outcomes["ack"] != 1 || outcomes["recorded"] != 1 {
		t.Fatalf("group settlements = %v, want one ack and one recorded", outcomes)
	}
	return notModified, settled
}

func TestGroupedNotModifiedReplayKeepsLearnedInterval(t *testing.T) {
	for _, notModifiedFirst := range []bool{false, true} {
		t.Run(
			map[bool]string{false: "full first", true: "not modified first"}[notModifiedFirst],
			func(t *testing.T) {
				group := openGroupedConditionalRecrawl(t)
				replay, settled := group.group(t, false, notModifiedFirst)
				group.stream.out <- replay
				stop := runRedirectConsumer(t, group.consumer)
				if outcome := awaitRedirectSettlement(t, settled); outcome != "recorded" {
					stop()
					t.Fatalf("replay settlement = %q, want recorded", outcome)
				}
				stop()
				observed := conditionalBase.Add(2 * time.Hour)
				for _, check := range []struct {
					when time.Time
					want int
				}{
					{observed.Add(90*time.Minute - time.Nanosecond), 0},
					{observed.Add(90 * time.Minute), 1},
				} {
					due, err := group.frontier.ClaimDue(t.Context(), check.when, 10)
					if err != nil || len(due) != check.want {
						t.Fatalf(
							"due at %v = %+v, error = %v, want %d",
							check.when,
							due,
							err,
							check.want,
						)
					}
				}
			},
		)
	}
}

func TestGroupedRedirectPreservesNewerNotModified(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		for _, notModifiedFirst := range []bool{false, true} {
			name := map[bool]string{false: "enabled", true: "disabled"}[disabled] + "/" +
				map[bool]string{false: "redirect first", true: "not modified first"}[notModifiedFirst]
			t.Run(name, func(t *testing.T) {
				verifyGroupedRedirectPreservesNewerNotModified(t, disabled, notModifiedFirst)
			})
		}
	}
}

func verifyGroupedRedirectPreservesNewerNotModified(
	t *testing.T, disabled, notModifiedFirst bool,
) {
	t.Helper()
	group := openGroupedConditionalRecrawl(t)
	const source = "https://example.test/requested"
	redirect := runtimeRedirectBatch(
		"https://example.test/fetched",
		"redirect",
		conditionalBase.Add(time.Hour),
	)
	redirect.RedirectSourceURL = source
	redirect.ProfileHandle = group.profile.Handle
	redirect.ResponseValidators = firstValidators()
	settled := make(chan string, 2)
	redirectDelivery := redirectSettlingDelivery(redirect, settled)
	redirectDelivery.CrawlProfile = &group.profile
	notModified := groupedNotModifiedDelivery(group.revision, group.profile.Handle, settled)
	notModified.Batch.ObservedAt = conditionalBase.Add(2 * time.Hour)
	profile := group.profile
	if disabled {
		profile.RecrawlIfOlder = 0
	}
	notModified.CrawlProfile = &profile
	if notModifiedFirst {
		group.stream.out <- notModified
		group.stream.out <- redirectDelivery
	} else {
		group.stream.out <- redirectDelivery
		group.stream.out <- notModified
	}
	stop := runRedirectConsumer(t, group.consumer)
	outcomes := map[string]int{}
	for range 2 {
		outcomes[awaitRedirectSettlement(t, settled)]++
	}
	stop()
	if outcomes["ack"] != 1 || outcomes["recorded"] != 1 {
		t.Fatalf("settlements = %v, want one ack and one recorded", outcomes)
	}
	if binding, found, err := group.frontier.ValidatorBinding(t.Context(), source); err != nil ||
		found == disabled || (found && !binding.ObservedAt.Equal(notModified.Batch.ObservedAt)) {
		t.Fatalf("binding = %+v, present = %v, error = %v", binding, found, err)
	}
	dueAt := notModified.Batch.ObservedAt.Add(90 * time.Minute)
	wantDue := 1
	if disabled {
		wantDue = 0
	}
	for _, check := range []struct {
		when time.Time
		want int
	}{
		{dueAt.Add(-time.Nanosecond), 0},
		{dueAt, wantDue},
	} {
		due, err := group.frontier.ClaimDue(t.Context(), check.when, 10)
		if err != nil || len(due) != check.want || (len(due) == 1 && due[0].URL != source) {
			t.Fatalf("due at %v = %+v, error = %v, want %d", check.when, due, err, check.want)
		}
	}
	if disabled {
		assertDisabledRedirectSuperseded(t, group, redirect.SourceURL, profile, settled)
	}
}

func assertDisabledRedirectSuperseded(
	t *testing.T,
	group groupedConditionalRecrawl,
	target string,
	profile yagocrawlcontract.CrawlProfile,
	settled chan string,
) {
	t.Helper()
	stored, found, err := group.directory.Document(t.Context(), target)
	if err != nil || found {
		t.Fatalf("superseded redirect target = %+v, present = %t, error = %v", stored, found, err)
	}
	full := runtimeRedirectBatch(
		"https://example.test/requested",
		"first",
		conditionalBase.Add(2*time.Hour),
	)
	full.ProfileHandle = profile.Handle
	delivery := redirectSettlingDelivery(full, settled)
	delivery.CrawlProfile = &profile
	group.stream.out <- delivery
	verifyRedirectSettlements(t, group.consumer, settled, 1)
	due, err := group.frontier.ClaimDue(t.Context(), conditionalBase.Add(365*24*time.Hour), 10)
	if err != nil || len(due) != 0 {
		t.Fatalf("disabled schedule after unconditional fetch = %+v, error = %v", due, err)
	}
}

func TestGroupedNewerFullFetchReplacesEarlierNotModified(t *testing.T) {
	for _, notModifiedFirst := range []bool{false, true} {
		t.Run(
			map[bool]string{false: "full first", true: "not modified first"}[notModifiedFirst],
			func(t *testing.T) {
				group := openGroupedConditionalRecrawl(t)
				const source = "https://example.test/requested"
				settled := make(chan string, 2)
				full := runtimeRedirectBatch(source, "first", conditionalBase.Add(2*time.Hour))
				full.ProfileHandle = group.profile.Handle
				full.ResponseValidators = firstValidators()
				fullDelivery := redirectSettlingDelivery(full, settled)
				fullDelivery.CrawlProfile = &group.profile
				notModified := groupedNotModifiedDelivery(
					group.revision,
					group.profile.Handle,
					settled,
				)
				notModified.Batch.ObservedAt = conditionalBase.Add(time.Hour)
				notModified.CrawlProfile = &group.profile
				if notModifiedFirst {
					group.stream.out <- notModified
					group.stream.out <- fullDelivery
				} else {
					group.stream.out <- fullDelivery
					group.stream.out <- notModified
				}
				stop := runRedirectConsumer(t, group.consumer)
				outcomes := map[string]int{}
				for range 2 {
					outcomes[awaitRedirectSettlement(t, settled)]++
				}
				stop()
				if outcomes["ack"] != 1 || outcomes["recorded"] != 1 {
					t.Fatalf("settlements = %v, want one ack and one recorded", outcomes)
				}
				binding, found, err := group.frontier.ValidatorBinding(t.Context(), source)
				if err != nil || !found || !binding.Revision.Matches(group.revision) ||
					!binding.ObservedAt.Equal(full.ObservedAt) {
					t.Fatalf(
						"binding = %+v, present = %v, error = %v, want the same revision and newer timestamp",
						binding,
						found,
						err,
					)
				}
			},
		)
	}
}

func TestGroupedNotModifiedConflictKeepsNewestRedirectArtifacts(t *testing.T) {
	for _, conflict := range []bool{false, true} {
		for _, newerFirst := range []bool{false, true} {
			t.Run(
				map[bool]string{false: "redirect only", true: "with conflict"}[conflict]+"/"+
					map[bool]string{false: "older first", true: "newer first"}[newerFirst],
				func(t *testing.T) { verifyGroupedRedirectArtifacts(t, conflict, newerFirst) },
			)
		}
	}
}

func verifyGroupedRedirectArtifacts(t *testing.T, conflict, newerFirst bool) {
	t.Helper()
	const target = "https://example.test/target"
	const source = "https://example.test/requested"
	vault, err := memvault.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = vault.Close() })
	storage, err := openNodeStorage(t.Context(), vault, "")
	if err != nil {
		t.Fatal(err)
	}
	if closer, ok := storage.searchIndex.(interface{ Close() error }); ok {
		t.Cleanup(func() { _ = closer.Close() })
	}
	stream := &redirectTestStream{out: make(chan crawlresults.IngestDelivery, 4)}
	ingest, err := openCrawlIngestRuntime(crawlConfig{}, storage, vault, stream)
	if err != nil {
		t.Fatal(err)
	}
	profile := yagocrawlcontract.CrawlProfile{Handle: "profile", RecrawlIfOlder: time.Hour}
	if err := ingest.frontier.RecordProfile(
		t.Context(),
		profile,
		yagocrawlcontract.CrawlOrderPriorityNormal,
	); err != nil {
		t.Fatal(err)
	}
	revision := seedGroupedConditionalSource(t, stream, ingest.consumer, ingest.frontier, profile)
	hash, err := yagomodel.HashURL(target)
	if err != nil {
		t.Fatal(err)
	}
	word := yagomodel.WordHash("ABCDEFGHIJKL")
	older := groupedRedirectArtifactBatch(
		"older",
		conditionalBase.Add(time.Hour),
		profile.Handle,
		hash,
		word,
	)
	newer := groupedRedirectArtifactBatch(
		"newer",
		conditionalBase.Add(2*time.Hour),
		profile.Handle,
		hash,
		word,
	)
	if newerFirst {
		older, newer = newer, older
	}
	settled := make(chan string, 4)
	stream.out <- redirectSettlingDelivery(older, settled)
	total := 2
	if conflict {
		total += 2
		full := runtimeRedirectBatch(source, "first", conditionalBase.Add(15*time.Minute))
		full.ProfileHandle = profile.Handle
		full.ResponseValidators = firstValidators()
		stream.out <- redirectSettlingDelivery(full, settled)
		notModified := groupedNotModifiedDelivery(revision, profile.Handle, settled)
		notModified.Batch.ObservedAt = conditionalBase.Add(30 * time.Minute)
		stream.out <- notModified
	}
	stream.out <- redirectSettlingDelivery(newer, settled)
	verifyGroupedArtifactSettlements(t, ingest.consumer, settled, total, conflict)
	assertNewestRedirectArtifacts(t, storage, target, hash.Hash(), word)
}

func verifyGroupedArtifactSettlements(
	t *testing.T,
	consumer *crawlresults.IngestConsumer,
	settled <-chan string,
	total int,
	conflict bool,
) {
	t.Helper()
	stop := runRedirectConsumer(t, consumer)
	outcomes := map[string]int{}
	for range total {
		outcomes[awaitRedirectSettlement(t, settled)]++
	}
	stop()
	wantRecorded := 0
	if conflict {
		wantRecorded = 1
	}
	if outcomes["ack"] != total-wantRecorded || outcomes["recorded"] != wantRecorded {
		t.Fatalf("settlements = %v", outcomes)
	}
}

func groupedRedirectArtifactBatch(
	version string, at time.Time, profile string, hash yagomodel.URLHash, word yagomodel.Hash,
) yagocrawlcontract.IngestBatch {
	const target = "https://example.test/target"
	batch := runtimeRedirectBatch(target, version, at)
	batch.RedirectSourceURL = "https://example.test/" + version
	batch.ProfileHandle = profile
	batch.Metadata = []yagomodel.URIMetadataRow{{Properties: map[string]string{
		yagomodel.URLMetaHash: hash.String(),
		yagomodel.URLMetaURL:  yagomodel.EncodeBase64WireForm(target),
		"version":             version,
	}}}
	batch.Postings = []yagomodel.RWIPosting{{WordHash: word, Properties: map[string]string{
		yagomodel.ColURLHash: hash.String(), "version": version,
	}}}
	return batch
}

func assertNewestRedirectArtifacts(
	t *testing.T, storage nodeStorage, target string, hash, word yagomodel.Hash,
) {
	t.Helper()
	stored, found, err := storage.documentDirectory.Document(t.Context(), target)
	if err != nil || !found || stored.ContentHash != "sha256:newer" {
		t.Fatalf("target = %+v, present = %v, error = %v", stored, found, err)
	}
	rows, err := storage.urlDirectory.RowsByHash(t.Context(), []yagomodel.Hash{hash})
	if err != nil || len(rows) != 1 || rows[0].Properties["version"] != "newer" {
		t.Fatalf("metadata = %+v, error = %v, want newer metadata", rows, err)
	}
	var postings []yagomodel.RWIPosting
	if err := storage.postings.ScanWord(
		t.Context(),
		word,
		func(posting yagomodel.RWIPosting) (bool, error) {
			postings = append(postings, posting)
			return true, nil
		},
	); err != nil {
		t.Fatal(err)
	}
	if len(postings) != 1 || postings[0].Properties["version"] != "newer" {
		t.Fatalf("postings = %+v, want newer posting", postings)
	}
}

func TestDisabledNotModifiedPreservesNewerRedirectTargetEvidence(t *testing.T) {
	group := openGroupedConditionalRecrawl(t)
	settled := make(chan string, 1)
	redirect := runtimeRedirectBatch(
		"https://example.test/requested",
		"first",
		conditionalBase.Add(2*time.Hour),
	)
	redirect.ObservationID = "newer-redirect"
	redirect.RedirectSourceURL = "https://example.test/other"
	redirect.ProfileHandle = group.profile.Handle
	redirect.ResponseValidators = firstValidators()
	delivery := redirectSettlingDelivery(redirect, settled)
	delivery.CrawlProfile = &group.profile
	group.stream.out <- delivery
	assertConditionalRetrySettlement(t, group.consumer, settled, "ack")
	disabled := group.profile
	disabled.RecrawlIfOlder = 0
	page := groupedNotModifiedDelivery(group.revision, group.profile.Handle, settled)
	page.Batch.ObservedAt = conditionalBase.Add(time.Hour)
	page.Batch.ObservationID = "disabled-not-modified"
	page.CrawlProfile = &disabled
	group.stream.out <- page
	assertConditionalRetrySettlement(t, group.consumer, settled, "recorded")
	older := runtimeRedirectBatch(
		page.Batch.SourceURL,
		"older",
		conditionalBase.Add(30*time.Minute),
	)
	older.ObservationID = "older-full"
	older.ProfileHandle = group.profile.Handle
	delivery = redirectSettlingDelivery(older, settled)
	delivery.CrawlProfile = &group.profile
	group.stream.out <- delivery
	assertConditionalRetrySettlement(t, group.consumer, settled, "ack")
	stored, found, err := group.directory.Document(t.Context(), page.Batch.SourceURL)
	if err != nil || !found || !group.revision.Matches(storedDocumentRevision(stored)) {
		t.Fatalf("stored document = %+v, present = %t, error = %v", stored, found, err)
	}
	due, err := group.frontier.ClaimDue(t.Context(), conditionalBase.Add(365*24*time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range due {
		if item.URL == page.Batch.SourceURL {
			t.Fatalf("older fetch recreated source schedule: %+v", due)
		}
	}
}

func TestGroupedDisabledNotModifiedSupersedesOlderFullFetch(t *testing.T) {
	for _, notModifiedFirst := range []bool{false, true} {
		t.Run(
			map[bool]string{false: "full first", true: "not modified first"}[notModifiedFirst],
			func(t *testing.T) {
				group := openGroupedConditionalRecrawl(t)
				group.group(t, true, notModifiedFirst)
				stored, found, err := group.directory.Document(
					t.Context(),
					"https://example.test/requested",
				)
				if err != nil || !found || stored.ContentHash != group.revision.ContentHash ||
					!stored.FetchedAt.Equal(group.revision.FetchedAt) {
					t.Fatalf("stored document = %+v, present = %t, error = %v", stored, found, err)
				}
				due, err := group.frontier.ClaimDue(
					t.Context(),
					conditionalBase.Add(365*24*time.Hour),
					10,
				)
				if err != nil || len(due) != 0 {
					t.Fatalf("disabled schedule due = %+v, error = %v, want none", due, err)
				}
			},
		)
	}
}

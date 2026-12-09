package yagonode

import (
	"bytes"
	"crypto/sha256"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/crawlresults"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const orderingSource = "https://example.test/requested"

var orderingWord = yagomodel.WordHash("ABCDEFGHIJKL")

type notModifiedOrderingRun struct {
	engine  *completionRejectingEngine
	vault   *vault.Vault
	storage nodeStorage
	runtime crawlIngestRuntime
	stream  *redirectTestStream
	profile yagocrawlcontract.CrawlProfile
	settled chan string
	page    crawlresults.IngestDelivery
}

func openNotModifiedOrderingRun(t *testing.T) notModifiedOrderingRun {
	t.Helper()
	engine := &completionRejectingEngine{ctrlEngine: newCtrlEngine()}
	vault, err := vault.New(engine)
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
	stream := &redirectTestStream{out: make(chan crawlresults.IngestDelivery, 2)}
	runtime, err := openCrawlIngestRuntime(crawlConfig{}, storage, vault, stream)
	if err != nil {
		t.Fatal(err)
	}
	profile := yagocrawlcontract.CrawlProfile{Handle: "profile", RecrawlIfOlder: time.Hour}
	if err := runtime.frontier.RecordProfile(
		t.Context(),
		profile,
		yagocrawlcontract.CrawlOrderPriorityNormal,
	); err != nil {
		t.Fatal(err)
	}
	run := notModifiedOrderingRun{
		engine:  engine,
		vault:   vault,
		storage: storage,
		runtime: runtime,
		stream:  stream,
		profile: profile,
		settled: make(chan string, 2),
	}
	first := orderingArtifactBatch(t, "first", conditionalBase)
	first.ProfileHandle = profile.Handle
	first.ResponseValidators = firstValidators()
	run.deliver(t, first)
	binding, found, err := runtime.frontier.ValidatorBinding(t.Context(), orderingSource)
	if err != nil || !found {
		t.Fatalf("initial binding = %+v, present = %t, error = %v", binding, found, err)
	}
	run.page = groupedNotModifiedDelivery(binding.Revision, profile.Handle, run.settled)
	run.page.Batch.ObservedAt = conditionalBase.Add(2 * time.Hour)
	run.page.Batch.ObservationID = "middle"
	run.page.Batch.ResponseValidators = &yagocrawlcontract.HTTPValidators{ETag: `"current"`}
	run.page.CrawlProfile = &run.profile
	stream.out <- run.page
	assertConditionalRetrySettlement(t, runtime.consumer, run.settled, "recorded")
	return run
}

func orderingArtifactBatch(
	t *testing.T,
	version string,
	at time.Time,
) yagocrawlcontract.IngestBatch {
	t.Helper()
	hash, err := yagomodel.HashURL(orderingSource)
	if err != nil {
		t.Fatal(err)
	}
	batch := runtimeRedirectBatch(orderingSource, version, at)
	batch.Metadata = []yagomodel.URIMetadataRow{{Properties: map[string]string{
		yagomodel.URLMetaHash: hash.String(),
		yagomodel.URLMetaURL:  yagomodel.EncodeBase64WireForm(orderingSource),
		"version":             version,
	}}}
	batch.Postings = []yagomodel.RWIPosting{{WordHash: orderingWord, Properties: map[string]string{
		yagomodel.ColURLHash: hash.String(), "version": version,
	}}}
	return batch
}

func (r notModifiedOrderingRun) deliver(t *testing.T, batch yagocrawlcontract.IngestBatch) {
	t.Helper()
	delivery := redirectSettlingDelivery(batch, r.settled)
	delivery.CrawlProfile = &r.profile
	r.stream.out <- delivery
	assertConditionalRetrySettlement(t, r.runtime.consumer, r.settled, "ack")
}

func (r notModifiedOrderingRun) assertArtifacts(t *testing.T, version string) {
	t.Helper()
	stored, found, err := r.storage.documentDirectory.Document(t.Context(), orderingSource)
	if err != nil || found != (version != "") ||
		(found && stored.ContentHash != "sha256:"+version) {
		t.Fatalf("document = %+v, present = %t, error = %v, want %q", stored, found, err, version)
	}
	hash, err := yagomodel.HashURL(orderingSource)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := r.storage.urlDirectory.RowsByHash(t.Context(), []yagomodel.Hash{hash.Hash()})
	if err != nil || len(rows) != boolSize(version != "") ||
		(len(rows) == 1 && rows[0].Properties["version"] != "first") {
		t.Fatalf("metadata = %+v, error = %v, want initial metadata when present", rows, err)
	}
	var postings []yagomodel.RWIPosting
	if err := r.storage.postings.ScanWord(
		t.Context(),
		orderingWord,
		func(posting yagomodel.RWIPosting) (bool, error) {
			postings = append(postings, posting)
			return true, nil
		},
	); err != nil {
		t.Fatal(err)
	}
	if len(postings) != boolSize(version != "") ||
		(len(postings) == 1 && postings[0].Properties["version"] != version) {
		t.Fatalf("postings = %+v, want %q", postings, version)
	}
}

func boolSize(present bool) int {
	if present {
		return 1
	}
	return 0
}

func (r notModifiedOrderingRun) assertSchedule(
	t *testing.T,
	version, tag string,
	observed, deadline time.Time,
) {
	t.Helper()
	binding, found, err := r.runtime.frontier.ValidatorBinding(t.Context(), orderingSource)
	if err != nil || !found || binding.Revision.ContentHash != "sha256:"+version ||
		binding.Validators.ETag != tag || !binding.ObservedAt.Equal(observed) {
		t.Fatalf("binding = %+v, present = %t, error = %v", binding, found, err)
	}
	for _, check := range []struct {
		at   time.Time
		want int
	}{{deadline.Add(-time.Nanosecond), 0}, {deadline, 1}} {
		due, err := r.runtime.frontier.ClaimDue(t.Context(), check.at, 1)
		if err != nil || len(due) != check.want || (len(due) == 1 && due[0].URL != orderingSource) {
			t.Fatalf("due at %v = %+v, error = %v, want %d", check.at, due, err, check.want)
		}
	}
}

func (r notModifiedOrderingRun) observationBytes(t *testing.T) []byte {
	t.Helper()
	key := sha256.Sum256([]byte(orderingSource))
	var raw []byte
	if err := r.vault.View(t.Context(), func(tx *vault.Txn) error {
		value, found := tx.ReadBucketValue("crawl_url_observations", vault.Key(key[:]))
		if !found {
			t.Fatal("observation missing")
		}
		raw = bytes.Clone(value)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestEqualTimeNotModifiedReplayLeavesHistoryUnchanged(t *testing.T) {
	run := openNotModifiedOrderingRun(t)
	before := run.observationBytes(t)
	writes := run.engine.writes
	replay := run.page
	replay.Batch.ObservationID = "z-replay"
	run.stream.out <- replay
	assertConditionalRetrySettlement(t, run.runtime.consumer, run.settled, "recorded")
	if run.engine.writes != writes {
		t.Fatalf("equal-time replay wrote history: %d writes", run.engine.writes-writes)
	}
	if after := run.observationBytes(t); !bytes.Equal(after, before) {
		t.Fatalf("equal-time replay changed history: %s", after)
	}
	full := orderingArtifactBatch(t, "changed", run.page.Batch.ObservedAt)
	full.ObservationID = "t-between"
	full.ProfileHandle = run.profile.Handle
	full.ResponseValidators = &yagocrawlcontract.HTTPValidators{ETag: `"changed"`}
	run.deliver(t, full)
	run.assertArtifacts(t, "changed")
	run.assertSchedule(
		t,
		"changed",
		`"changed"`,
		full.ObservedAt,
		full.Document.FetchedAt.Add(time.Hour),
	)
}

func TestRecordedNotModifiedRefusesOlderRemoval(t *testing.T) {
	run := openNotModifiedOrderingRun(t)
	removal := yagocrawlcontract.IngestBatch{
		SourceURL:     orderingSource,
		ProfileHandle: run.profile.Handle,
		ObservationID: "removed",
		ObservedAt:    run.page.Batch.ObservedAt.Add(-time.Hour),
		Removed:       true,
	}
	run.deliver(t, removal)
	run.assertArtifacts(t, "first")
	run.assertSchedule(
		t,
		"first",
		`"current"`,
		run.page.Batch.ObservedAt,
		run.page.Batch.ObservedAt.Add(90*time.Minute),
	)
	removal.ObservedAt = run.page.Batch.ObservedAt.Add(time.Second)
	run.deliver(t, removal)
	run.assertArtifacts(t, "")
}

func TestRecordedNotModifiedRefusesEqualTimeLowerIDFullFetch(t *testing.T) {
	run := openNotModifiedOrderingRun(t)
	full := orderingArtifactBatch(t, "changed", run.page.Batch.ObservedAt)
	full.ObservationID = "a-older"
	full.ProfileHandle = run.profile.Handle
	full.ResponseValidators = &yagocrawlcontract.HTTPValidators{ETag: `"changed"`}
	run.deliver(t, full)
	run.assertArtifacts(t, "first")
	run.assertSchedule(
		t,
		"first",
		`"current"`,
		run.page.Batch.ObservedAt,
		run.page.Batch.ObservedAt.Add(90*time.Minute),
	)
	full.ObservationID = "z-newer"
	run.deliver(t, full)
	run.assertArtifacts(t, "changed")
	run.assertSchedule(
		t,
		"changed",
		`"changed"`,
		full.ObservedAt,
		full.Document.FetchedAt.Add(time.Hour),
	)
}

func TestRecordedNotModifiedRefusesOlderChangedDocument(t *testing.T) {
	run := openNotModifiedOrderingRun(t)
	full := orderingArtifactBatch(t, "changed", run.page.Batch.ObservedAt.Add(-time.Second))
	full.ProfileHandle = run.profile.Handle
	full.ResponseValidators = &yagocrawlcontract.HTTPValidators{ETag: `"changed"`}
	run.stream.out <- redirectSettlingDelivery(full, run.settled)
	run.stream.out <- run.page
	stop := runRedirectConsumer(t, run.runtime.consumer)
	outcomes := map[string]int{}
	for range 2 {
		outcomes[awaitRedirectSettlement(t, run.settled)]++
	}
	stop()
	if outcomes["ack"] != 1 || outcomes["recorded"] != 1 {
		t.Fatalf("settlements = %+v", outcomes)
	}
	run.assertArtifacts(t, "first")
	run.assertSchedule(
		t,
		"first",
		`"current"`,
		run.page.Batch.ObservedAt,
		run.page.Batch.ObservedAt.Add(90*time.Minute),
	)
	full.ObservedAt = run.page.Batch.ObservedAt.Add(time.Second)
	full.Document.FetchedAt = full.ObservedAt
	run.deliver(t, full)
	run.assertArtifacts(t, "changed")
	run.assertSchedule(
		t,
		"changed",
		`"changed"`,
		full.ObservedAt,
		full.Document.FetchedAt.Add(time.Hour),
	)
}

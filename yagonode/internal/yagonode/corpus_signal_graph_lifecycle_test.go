package yagonode

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/boltvault"
	"github.com/D4rk4/yago/yagonode/internal/corpussignals"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/hostlinks"
	"github.com/D4rk4/yago/yagonode/internal/hostrank"
	"github.com/D4rk4/yago/yagonode/internal/hosttrust"
	"github.com/D4rk4/yago/yagonode/internal/memvault"
	"github.com/D4rk4/yago/yagonode/internal/spellcheck"
	"github.com/D4rk4/yago/yagonode/internal/vault"
	"github.com/D4rk4/yago/yagonode/internal/wordforms"
)

func TestTemporaryGraphRepositoryFailures(t *testing.T) {
	openErr := errors.New("temporary vault failure")
	if _, closeRepository, err := openTemporaryGraphRepository(
		nil,
		openErr,
	); !errors.Is(err, openErr) ||
		closeRepository != nil {
		t.Fatalf("vault open failure = %v", err)
	}
	engine := newCtrlEngine()
	engine.failProvision[vault.Name("corpus_signal_checkpoints")] = true
	storage := ctrlVault(t, engine)
	if _, closeRepository, err := openTemporaryGraphRepository(
		storage,
		nil,
	); err == nil ||
		closeRepository != nil {
		t.Fatalf("repository open failure = %v", err)
	}
	if _, err := storage.UsedBytes(t.Context()); err == nil {
		t.Fatal("failed repository did not close its vault")
	}
	storage, err := memvault.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	repository, closeRepository, err := openTemporaryGraphRepository(storage, nil)
	if err != nil || repository == nil || closeRepository == nil {
		t.Fatalf("temporary repository = %v", err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := beginCorpusDomainGraph(
		canceled,
		repository,
		nil,
	); !errors.Is(
		err,
		context.Canceled,
	) {
		t.Fatalf("canceled graph begin = %v", err)
	}
	if _, err := beginCorpusDomainGraph(t.Context(), repository, nil); err != nil {
		t.Fatalf("graph begin = %v", err)
	}
	closeRepository()
	if _, err := storage.UsedBytes(t.Context()); err == nil {
		t.Fatal("repository close did not close its vault")
	}
}

func TestCorpusSignalCollectionRefusesRepositoryFailure(t *testing.T) {
	openErr := errors.New("temporary repository failure")
	refresh := &corpusSignalRefresh{}
	if _, err := refresh.collectCorpusSignals(
		t.Context(),
		nil,
		nil,
		openErr,
	); !errors.Is(
		err,
		openErr,
	) {
		t.Fatalf("collection error = %v", err)
	}
}

type graphWarningCapture struct {
	count  int
	fields map[string]int64
}

func (*graphWarningCapture) Enabled(context.Context, slog.Level) bool { return true }
func (h *graphWarningCapture) Handle(_ context.Context, record slog.Record) error {
	if record.Message == corpusSignalGraphLimitedMessage {
		h.count++
		record.Attrs(func(attribute slog.Attr) bool {
			h.fields[attribute.Key] = attribute.Value.Int64()
			return true
		})
	}
	return nil
}
func (h *graphWarningCapture) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *graphWarningCapture) WithGroup(string) slog.Handler      { return h }

func TestCorpusSignalGraphKeepsExternalLinkOnInternalLinkPage(t *testing.T) {
	for _, repeated := range []string{"https://source.example/a", "https://a.test/"} {
		links := make([]string, 65_536, 65_537)
		for index := range links {
			links[index] = repeated
		}
		corpus := &countedCorpus{documents: []documentstore.Document{{
			NormalizedURL: "https://source.example/", Outlinks: append(links, "https://z.test/"),
		}}}
		holder := hostrank.NewHolder()
		refresh := &corpusSignalRefresh{documents: corpus, hostRank: holder}
		refresh.scanAndPublish(t.Context())
		if holder.Current().Rank("z.test") != 1 {
			t.Fatalf("authority after repeated %q = %#v", repeated, holder.Current())
		}
	}
}

func TestCorpusSignalGraphLinkLimitPreservesOtherSignals(t *testing.T) {
	capture := &graphWarningCapture{fields: map[string]int64{}}
	previous := slog.Default()
	slog.SetDefault(slog.New(capture))
	t.Cleanup(func() { slog.SetDefault(previous) })
	const pageTargets = 16_384
	links := make([]string, pageTargets+1)
	for index := range links {
		links[index] = fmt.Sprintf("https://target-%05d.example/", index)
	}
	corpus := &countedCorpus{documents: []documentstore.Document{{
		NormalizedURL: "https://source.example/", Outlinks: links,
		Title: "golang golang running", ExtractedText: "golang golang runs running",
	}}}
	holder := hostrank.NewHolder()
	spelling := spellcheck.NewHolder()
	forms := wordforms.NewHolder()
	hosts := hostlinks.NewSnapshotHolder()
	refresh := &corpusSignalRefresh{
		documents:        corpus,
		hostRank:         holder,
		spell:            spelling,
		wordForms:        forms,
		includeWordForms: true,
		hostLinks:        hosts,
	}
	refresh.scanAndPublish(t.Context())
	if holder.Current().Rank("target-00000.example") != 1 ||
		holder.Current().Rank("target-16383.example") != 1 ||
		holder.Current().Rank("target-16384.example") != 0 {
		t.Fatalf("limited authority domains = %d", holder.Current().Len())
	}
	if _, ok := spelling.Current().
		Suggest("golnag"); !ok ||
		len(hosts.IncomingHostLinks(t.Context()).LinkedHosts) == 0 {
		t.Fatal("link limit suppressed spelling or host links")
	}
	if got := forms.Current().Variants("running"); !slices.Contains(got, "runs") {
		t.Fatalf("link limit suppressed word forms: %v", got)
	}
	if capture.count != 1 || capture.fields["pageTargets"] != 1 ||
		capture.fields["domainVotes"] != 0 ||
		capture.fields["votes"] != 0 ||
		capture.fields["edges"] != 0 {
		t.Fatalf("limit warning = %d, %#v", capture.count, capture.fields)
	}
	corpus.documents[0].Outlinks = links[:pageTargets]
	refresh.scanAndPublish(t.Context())
	if capture.count != 1 {
		t.Fatalf("warning below limit: %d", capture.count)
	}
}

type authorityCancelContext struct {
	context.Context
	checks   int
	canceled bool
}

func (c *authorityCancelContext) Err() error {
	for _, frame := range callers() {
		if frame == "github.com/D4rk4/yago/yagonode/internal/hostrank.ComputeGraphAuthority" {
			c.checks++
			if c.checks >= 3 {
				c.canceled = true
				return context.Canceled
			}
			break
		}
	}
	if c.canceled {
		return context.Canceled
	}
	if err := c.Context.Err(); err != nil {
		return fmt.Errorf("authority context: %w", err)
	}
	return nil
}

func callers() []string {
	var addresses [32]uintptr
	count := runtime.Callers(2, addresses[:])
	frames := runtime.CallersFrames(addresses[:count])
	var names []string
	for {
		frame, more := frames.Next()
		names = append(names, frame.Function)
		if !more {
			return names
		}
	}
}

func TestCorpusSignalTrustChangeRetainsUnpersistedGraph(t *testing.T) {
	path := filepath.Join(t.TempDir(), "signals.db")
	storage, err := boltvault.Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	repository, err := corpussignals.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	corpus := &countedCorpus{documents: []documentstore.Document{{
		NormalizedURL: "https://source.example/",
		Outlinks:      []string{"https://first.test/"},
	}}}
	holder := hostrank.NewHolder()
	trust := &mutableHostTrustPolicy{
		policy: hosttrust.Policy{Domains: []string{"source.example"}, Blend: 0.5},
	}
	refresh := &corpusSignalRefresh{
		documents:   corpus,
		hostRank:    holder,
		checkpoints: repository,
		trust:       trust,
	}
	refresh.scanAndPublish(t.Context())
	checkpoint, found, err := repository.Load(t.Context())
	if err != nil || !found {
		t.Fatalf("load = %t, %v", found, err)
	}
	checkpoint.Graph = hostrank.DomainGraph{
		Domains: []string{"new.example", "new.test"},
		Edges:   []hostrank.DomainEdge{{Source: 0, Target: 1, FullPages: 1}},
	}
	checkpoint.Authority, err = hostrank.ComputeGraphAuthority(
		t.Context(),
		checkpoint.Graph,
		hostrank.DomainOptions{},
	)
	if err != nil {
		t.Fatal(err)
	}
	refresh.acceptCheckpoint(checkpoint, false)
	if err := storage.Close(); err != nil {
		t.Fatal(err)
	}
	checkRetainedGraphTrust(t, refresh, trust, checkpoint.Graph)
	storage, err = boltvault.Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	repository, err = corpussignals.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	refresh.checkpoints = repository
	refresh.publishAuthority(t.Context())
	loaded, found, err := repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(loaded.Graph, checkpoint.Graph) ||
		!reflect.DeepEqual(loaded.Authority, holder.Current()) ||
		!reflect.DeepEqual(
			loaded.TrustDomains,
			trust.policy.Domains,
		) || loaded.TrustBlend != trust.policy.Blend ||
		refresh.domainGraph.Domains != nil {
		t.Fatalf(
			"trust change did not persist retained graph: %#v, %t, %v",
			loaded.Graph,
			found,
			err,
		)
	}
}

func checkRetainedGraphTrust(
	t *testing.T,
	refresh *corpusSignalRefresh,
	trust *mutableHostTrustPolicy,
	graph hostrank.DomainGraph,
) {
	t.Helper()
	for _, policy := range []hosttrust.Policy{
		{Domains: []string{"new.test"}, Blend: 0.8},
		{Domains: []string{"new.example"}, Blend: 0.4},
	} {
		trust.policy = policy
		refresh.publishAuthority(t.Context())
		expected, err := hostrank.ComputeGraphAuthority(t.Context(), graph, hostrank.DomainOptions{
			TrustedDomains: policy.Domains, TrustBlend: policy.Blend,
		})
		if err != nil || !reflect.DeepEqual(refresh.hostRank.Current(), expected) ||
			!reflect.DeepEqual(refresh.domainGraph, graph) {
			t.Fatalf(
				"trust change lost unpersisted graph: %#v, %v",
				refresh.hostRank.Current(),
				err,
			)
		}
	}
}

type authorityWriteCancelContext struct {
	context.Context
	canceled bool
}

func (c *authorityWriteCancelContext) Err() error {
	if c.canceled ||
		slices.Contains(
			callers(),
			"github.com/D4rk4/yago/yagonode/internal/corpussignals.(*CheckpointRepository).ReplaceAuthority",
		) {
		c.canceled = true
		return context.Canceled
	}
	if err := c.Context.Err(); err != nil {
		return fmt.Errorf("authority write context: %w", err)
	}
	return nil
}

func TestCorpusSignalTrustChangeRetriesAuthorityPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "signals.db")
	storage, err := boltvault.Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	repository, err := corpussignals.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	corpus := &generationCorpus{
		countedCorpus: countedCorpus{documents: []documentstore.Document{{
			NormalizedURL: "https://source.example/",
			Outlinks:      []string{"https://target.test/"},
		}}},
		generation: 7,
	}
	holder := hostrank.NewHolder()
	trust := &mutableHostTrustPolicy{policy: hosttrust.Policy{Domains: []string{}}}
	refresh := &corpusSignalRefresh{
		documents:   corpus,
		hostRank:    holder,
		checkpoints: repository,
		trust:       trust,
	}
	refresh.scanAndPublish(t.Context())
	initial, found, err := repository.Load(t.Context())
	if err != nil || !found || refresh.domainGraph.Domains != nil {
		t.Fatalf("initial checkpoint = %t, %v", found, err)
	}
	trust.policy = hosttrust.Policy{Domains: []string{"source.example"}, Blend: 0.6}
	refresh.publishAuthority(t.Context())
	updated, found, err := repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(updated.Graph, initial.Graph) ||
		!reflect.DeepEqual(updated.Authority, holder.Current()) ||
		!reflect.DeepEqual(
			updated.TrustDomains,
			trust.policy.Domains,
		) || updated.TrustBlend != trust.policy.Blend ||
		updated.GraphSlot != initial.GraphSlot || updated.AuthoritySlot == initial.AuthoritySlot ||
		refresh.domainGraph.Domains != nil {
		t.Fatalf("updated checkpoint = %#v, %t, %v", updated, found, err)
	}
	refresh.scanAndPublish(t.Context())
	if corpus.scans.Load() != 1 {
		t.Fatalf("successful trust change repeated scan: %d", corpus.scans.Load())
	}
	trust.policy = hosttrust.Policy{Domains: []string{"target.test"}, Blend: 0.4}
	ctx := &authorityWriteCancelContext{Context: t.Context()}
	refresh.publishAuthority(ctx)
	if !ctx.canceled || !reflect.DeepEqual(refresh.domainGraph, updated.Graph) ||
		reflect.DeepEqual(holder.Current(), updated.Authority) {
		t.Fatal("failed authority write did not retain the updated graph")
	}
	unchanged, found, err := repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(unchanged.Authority, updated.Authority) ||
		unchanged.TrustBlend != updated.TrustBlend {
		t.Fatalf("failed authority write changed checkpoint: %t, %v", found, err)
	}
	refresh.scanAndPublish(t.Context())
	recovered, found, err := repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(recovered.Graph, updated.Graph) ||
		!reflect.DeepEqual(recovered.Authority, holder.Current()) ||
		!reflect.DeepEqual(recovered.TrustDomains, trust.policy.Domains) ||
		recovered.TrustBlend != trust.policy.Blend || refresh.domainGraph.Domains != nil {
		t.Fatalf("recovered checkpoint = %#v, %t, %v", recovered, found, err)
	}
	if corpus.scans.Load() != 2 {
		t.Fatalf("trust persistence retry scans = %d, want 2", corpus.scans.Load())
	}
	refresh.scanAndPublish(t.Context())
	if corpus.scans.Load() != 2 {
		t.Fatalf("durable trust checkpoint repeated: scans = %d", corpus.scans.Load())
	}
}

func TestCorpusSignalTrustChangeRetriesGraphLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "signals.db")
	storage, err := boltvault.Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	repository, err := corpussignals.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	corpus := &generationCorpus{
		countedCorpus: countedCorpus{documents: []documentstore.Document{{
			NormalizedURL: "https://source.example/",
			Outlinks:      []string{"https://target.test/"},
		}}},
		generation: 7,
	}
	trust := &mutableHostTrustPolicy{policy: hosttrust.Policy{Domains: []string{}}}
	refresh := &corpusSignalRefresh{
		documents: corpus, hostRank: hostrank.NewHolder(), checkpoints: repository, trust: trust,
	}
	refresh.scanAndPublish(t.Context())
	if err := storage.Close(); err != nil {
		t.Fatal(err)
	}
	trust.policy = hosttrust.Policy{Domains: []string{"source.example"}, Blend: 0.5}
	refresh.publishAuthority(t.Context())
	storage, err = boltvault.Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	repository, err = corpussignals.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	refresh.checkpoints = repository
	refresh.scanAndPublish(t.Context())
	loaded, found, err := repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(loaded.TrustDomains, trust.policy.Domains) ||
		loaded.TrustBlend != trust.policy.Blend ||
		!reflect.DeepEqual(loaded.Authority, refresh.hostRank.Current()) {
		t.Fatalf("trust after graph load retry = %#v, %t, %v", loaded.TrustDomains, found, err)
	}
	if corpus.scans.Load() != 2 {
		t.Fatalf("graph load retry scans = %d, want 2", corpus.scans.Load())
	}
	refresh.scanAndPublish(t.Context())
	if corpus.scans.Load() != 2 {
		t.Fatalf("durable trust checkpoint repeated: scans = %d", corpus.scans.Load())
	}
}

func TestCorpusSignalTrustChangeRetriesMissingGraph(t *testing.T) {
	storage, err := boltvault.Open(filepath.Join(t.TempDir(), "signals.db"), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	repository, err := corpussignals.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	corpus := &generationCorpus{
		countedCorpus: countedCorpus{documents: []documentstore.Document{{
			NormalizedURL: "https://source.example/",
			Outlinks:      []string{"https://target.test/"},
		}}},
		generation: 7,
	}
	trust := &mutableHostTrustPolicy{policy: hosttrust.Policy{Domains: []string{}}}
	refresh := &corpusSignalRefresh{
		documents: corpus, hostRank: hostrank.NewHolder(), checkpoints: repository, trust: trust,
	}
	refresh.scanAndPublish(t.Context())
	published := refresh.hostRank.Current()
	emptyStorage, err := boltvault.Open(filepath.Join(t.TempDir(), "empty.db"), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = emptyStorage.Close() })
	emptyRepository, err := corpussignals.Open(emptyStorage)
	if err != nil {
		t.Fatal(err)
	}
	refresh.checkpoints = emptyRepository
	trust.policy = hosttrust.Policy{Domains: []string{"source.example"}, Blend: 0.5}
	refresh.publishAuthority(t.Context())
	if refresh.scannedInput.recorded || !reflect.DeepEqual(refresh.hostRank.Current(), published) {
		t.Fatal("missing graph replaced authority or prevented a retry")
	}
	refresh.scanAndPublish(t.Context())
	loaded, found, err := emptyRepository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(loaded.TrustDomains, trust.policy.Domains) ||
		loaded.TrustBlend != trust.policy.Blend ||
		!reflect.DeepEqual(loaded.Authority, refresh.hostRank.Current()) {
		t.Fatalf("trust after missing graph retry = %#v, %t, %v", loaded.TrustDomains, found, err)
	}
	refresh.scanAndPublish(t.Context())
	if corpus.scans.Load() != 2 {
		t.Fatalf("missing graph retry scans = %d, want 2", corpus.scans.Load())
	}
}

type publicationCancelContext struct {
	context.Context
	cancel    context.CancelFunc
	completed int
}

func (c *publicationCancelContext) Err() error {
	if slices.Contains(
		callers(),
		"github.com/D4rk4/yago/yagonode/internal/hostrank.propagateGraphRank",
	) {
		c.completed++
	} else if c.completed > 0 &&
		slices.Contains(
			callers(),
			"github.com/D4rk4/yago/yagonode/internal/yagonode.(*corpusSignalRefresh).publishCorpusScan",
		) {
		c.cancel()
	}
	if err := c.Context.Err(); err != nil {
		return fmt.Errorf("publication context: %w", err)
	}
	return nil
}

func TestCorpusSignalCancellationBeforePublication(t *testing.T) {
	storage, err := boltvault.Open(filepath.Join(t.TempDir(), "signals.db"), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	repository, err := corpussignals.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	corpus := &countedCorpus{documents: []documentstore.Document{{
		NormalizedURL: "https://source.example/", Outlinks: []string{"https://first.test/"},
	}}}
	refresh := &corpusSignalRefresh{
		documents:   corpus,
		hostRank:    hostrank.NewHolder(),
		checkpoints: repository,
	}
	refresh.scanAndPublish(t.Context())
	before, found, err := repository.Load(t.Context())
	if err != nil || !found {
		t.Fatalf("initial checkpoint = %t, %v", found, err)
	}
	published := refresh.hostRank.Current()
	corpus.documents[0].Outlinks = []string{"https://second.test/"}
	base, cancel := context.WithCancel(t.Context())
	ctx := &publicationCancelContext{Context: base, cancel: cancel}
	refresh.scanAndPublish(ctx)
	cancel()
	if ctx.completed == 0 || !reflect.DeepEqual(refresh.hostRank.Current(), published) {
		t.Fatal("cancellation before publication changed authority")
	}
	after, found, err := repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(after, before) {
		t.Fatalf("checkpoint after cancellation = %#v, %t, %v", after, found, err)
	}
	refresh.scanAndPublish(t.Context())
	if refresh.hostRank.Current().Confidence("second.test") <= 0 {
		t.Fatal("graph retry did not publish the replacement")
	}
}

type graphStageCancelContext struct {
	context.Context
	cancel context.CancelFunc
	stage  string
}

func (c *graphStageCancelContext) Err() error {
	if slices.Contains(callers(), c.stage) {
		c.cancel()
	}
	if err := c.Context.Err(); err != nil {
		return fmt.Errorf("graph stage context: %w", err)
	}
	return nil
}

func TestCorpusSignalGraphStageFailuresPreserveCheckpoint(t *testing.T) {
	stages := []string{
		"github.com/D4rk4/yago/yagonode/internal/corpussignals.(*DomainGraphBuilder).AddPage",
		"github.com/D4rk4/yago/yagonode/internal/corpussignals.(*DomainGraphBuilder).Finish",
	}
	for _, stage := range stages {
		t.Run(stage, func(t *testing.T) { testCorpusSignalGraphStageFailure(t, stage) })
	}
}

func testCorpusSignalGraphStageFailure(t *testing.T, stage string) {
	t.Helper()
	storage, err := boltvault.Open(filepath.Join(t.TempDir(), "signals.db"), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	repository, err := corpussignals.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	corpus := &countedCorpus{documents: []documentstore.Document{{
		NormalizedURL: "https://source.example/", Outlinks: []string{"https://first.test/"},
	}}}
	refresh := &corpusSignalRefresh{
		documents:   corpus,
		hostRank:    hostrank.NewHolder(),
		checkpoints: repository,
	}
	refresh.scanAndPublish(t.Context())
	before, found, err := repository.Load(t.Context())
	if err != nil || !found {
		t.Fatalf("initial checkpoint = %t, %v", found, err)
	}
	published := refresh.hostRank.Current()
	corpus.documents[0].Outlinks = []string{"https://second.test/"}
	base, cancel := context.WithCancel(t.Context())
	ctx := &graphStageCancelContext{Context: base, cancel: cancel, stage: stage}
	refresh.scanAndPublish(ctx)
	cancel()
	if !errors.Is(ctx.Err(), context.Canceled) ||
		!reflect.DeepEqual(refresh.hostRank.Current(), published) {
		t.Fatal("canceled graph stage changed authority")
	}
	after, found, err := repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(after, before) {
		t.Fatalf("checkpoint after cancellation = %#v, %t, %v", after, found, err)
	}
	refresh.scanAndPublish(t.Context())
	if refresh.hostRank.Current().Confidence("second.test") <= 0 {
		t.Fatal("graph retry did not publish the replacement")
	}
}

func TestCorpusSignalGraphCancellationKeepsPublishedCheckpoint(t *testing.T) {
	storage, err := boltvault.Open(filepath.Join(t.TempDir(), "signals.db"), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	repository, err := corpussignals.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	corpus := &countedCorpus{
		documents: []documentstore.Document{
			{NormalizedURL: "https://source.example/", Outlinks: []string{"https://first.test/"}},
		},
	}
	holder := hostrank.NewHolder()
	refresh := &corpusSignalRefresh{documents: corpus, hostRank: holder, checkpoints: repository}
	refresh.scanAndPublish(t.Context())
	before, found, err := repository.Load(t.Context())
	if err != nil || !found {
		t.Fatalf("initial checkpoint = %t, %v", found, err)
	}
	published := holder.Current()
	corpus.documents[0].Outlinks = []string{"https://second.test/"}
	ctx := &authorityCancelContext{Context: t.Context()}
	refresh.scanAndPublish(ctx)
	if !ctx.canceled || ctx.checks < 3 || !reflect.DeepEqual(holder.Current(), published) {
		t.Fatalf("interrupted authority = %#v, checks = %d", holder.Current(), ctx.checks)
	}
	after, found, err := repository.Load(t.Context())
	if err != nil || !found || !reflect.DeepEqual(after, before) {
		t.Fatalf("interrupted checkpoint = %#v, %t, %v", after, found, err)
	}
}

func TestCorpusSignalGraphRebuildRepeatDeleteAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "signals.db")
	storage, err := boltvault.Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	repository, err := corpussignals.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	corpus := &countedCorpus{documents: []documentstore.Document{
		{
			NormalizedURL: "https://source.example/a",
			Outlinks:      []string{"https://target.test/", "https://target.test/second"},
		},
		{
			NormalizedURL:               "https://second.example/a",
			OutboundAnchorEvidenceKnown: true,
			OutboundAnchors: []documentstore.OutboundAnchor{
				{TargetURL: "https://target.test/"},
				{TargetURL: "https://ignored.test/", NoFollow: true},
			},
		},
	}}
	holder := hostrank.NewHolder()
	refresh := &corpusSignalRefresh{documents: corpus, hostRank: holder, checkpoints: repository}
	refresh.scanAndPublish(t.Context())
	if refresh.domainGraph.Domains != nil {
		t.Fatal("persisted graph remains in memory")
	}
	first := holder.Current()
	if first.Len() != 3 || first.Confidence("target.test") <= 0 {
		t.Fatalf("initial authority = %#v", first)
	}
	refresh.scanAndPublish(t.Context())
	if !reflect.DeepEqual(first, holder.Current()) {
		t.Fatalf("repeat changed authority: %#v", holder.Current())
	}
	corpus.documents = corpus.documents[:1]
	corpus.documents[0].Outlinks = []string{"https://replacement.test/"}
	refresh.scanAndPublish(t.Context())
	updated := holder.Current()
	if updated.Len() != 2 || updated.Confidence("replacement.test") <= 0 ||
		updated.Confidence("target.test") != 0 {
		t.Fatalf("replacement authority = %#v", updated)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	refresh.scanAndPublish(canceled)
	if !reflect.DeepEqual(updated, holder.Current()) {
		t.Fatal("cancellation replaced authority")
	}
	if err := storage.Close(); err != nil {
		t.Fatal(err)
	}
	storage, err = boltvault.Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	repository, err = corpussignals.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	restarted := hostrank.NewHolder()
	trust := &mutableHostTrustPolicy{
		policy: hosttrust.Policy{Domains: []string{"source.example"}, Blend: 0.5},
	}
	restored := &corpusSignalRefresh{
		documents:   corpus,
		hostRank:    restarted,
		checkpoints: repository,
		trust:       trust,
	}
	restored.restoreCheckpoint(t.Context())
	if restarted.Current().Len() != 2 || restarted.Current().Confidence("replacement.test") <= 0 {
		t.Fatalf("restored authority = %#v", restarted.Current())
	}
	if corpus.scans.Load() != 3 {
		t.Fatalf("restart scanned documents: %d", corpus.scans.Load())
	}
}

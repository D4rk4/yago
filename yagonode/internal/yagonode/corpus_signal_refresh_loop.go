package yagonode

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/corpussignals"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/hostlinks"
	"github.com/D4rk4/yago/yagonode/internal/hostrank"
	"github.com/D4rk4/yago/yagonode/internal/hosttrust"
	"github.com/D4rk4/yago/yagonode/internal/spellcheck"
	"github.com/D4rk4/yago/yagonode/internal/wordforms"
)

const (
	maximumDocumentAuthorityLinks      = 65_536
	defaultCorpusSignalRefreshInterval = 10 * time.Minute
	corpusSignalRefreshFailedMessage   = "corpus signal refresh scan failed"
	corpusSignalGraphLimitedMessage    = "domain graph evidence exceeded limits"
	hostAuthorityRefreshFailedMessage  = "host authority refresh failed"
	spellMinTermFrequency              = 2
	spellVocabularyTerms               = 8_192
	wordFormsVocabularyTerms           = 32_768
)

type hostTrustPolicySource interface {
	Current() hosttrust.Policy
	Changes() <-chan struct{}
}

type corpusSignalRefresh struct {
	documents            documentstore.StoredDocuments
	hostRank             *hostrank.Holder
	spell                *spellcheck.Holder
	wordForms            *wordforms.Holder
	hostLinks            *hostlinks.SnapshotHolder
	includeWordForms     bool
	trust                hostTrustPolicySource
	citations            []hostrank.Citation
	domainGraph          hostrank.DomainGraph
	citationsReady       bool
	spellingVocabulary   map[string]int
	wordFormsVocabulary  map[string]int
	wordFormsReady       bool
	hostLinkGraph        hostlinks.Graph
	hostLinksReady       bool
	completedAtUnixMilli int64
	scannedInput         corpusSignalScannedInput
	checkpoints          corpusSignalCheckpointRepository
	initialRefreshDelay  time.Duration
	readTime             func() time.Time
}

var newCorpusSignalRefreshDelay = func(interval time.Duration) (<-chan time.Time, func()) {
	timer := time.NewTimer(interval)

	return timer.C, func() { timer.Stop() }
}

func runCorpusSignalRefreshLoop(ctx context.Context, refresh *corpusSignalRefresh) {
	if refresh == nil {
		return
	}
	if refresh.initialRefreshDelay > 0 && !refresh.waitFor(ctx, refresh.initialRefreshDelay) {
		return
	}
	for ctx.Err() == nil {
		started := refresh.currentTime()
		paced := refresh.scanAndPublish(ctx)
		rest := corpusSignalRefreshRest(refresh.currentTime().Sub(started) - paced)
		if !refresh.waitFor(ctx, rest) {
			return
		}
	}
}

func (r *corpusSignalRefresh) waitFor(ctx context.Context, interval time.Duration) bool {
	delay, stop := newCorpusSignalRefreshDelay(interval)
	defer stop()
	var trustChanges <-chan struct{}
	if r.trust != nil {
		trustChanges = r.trust.Changes()
	}
	for {
		select {
		case <-ctx.Done():
			return false
		case <-delay:
			return true
		case _, open := <-trustChanges:
			if !open {
				trustChanges = nil
				continue
			}
			r.publishAuthority(ctx)
		}
	}
}

func (r *corpusSignalRefresh) scanAndPublish(ctx context.Context) time.Duration {
	if r.documents == nil {
		return 0
	}
	generation, known := corpusSignalInputGeneration(r.documents)
	if r.scannedInput.matches(generation, known) {
		slog.DebugContext(
			ctx,
			corpusSignalRefreshUnchangedMessage,
			slog.Uint64("writeGeneration", generation),
		)

		return 0
	}

	pacing := newCorpusSignalScanPacing(r.currentTime)
	if r.publishCorpusScan(ctx, pacing) {
		r.scannedInput = corpusSignalScannedInput{generation: generation, recorded: true}
	}

	return pacing.rested
}

func (r *corpusSignalRefresh) publishCorpusScan(
	ctx context.Context,
	pacing *corpusSignalScanPacing,
) bool {
	graphRepository, closeGraphRepository, err := r.graphRepository()
	if closeGraphRepository != nil {
		defer closeGraphRepository()
	}
	signals, err := r.collectCorpusSignals(ctx, pacing, graphRepository, err)
	if err != nil {
		slog.WarnContext(ctx, corpusSignalRefreshFailedMessage, slog.Any("error", err))
		return false
	}
	graph := signals.graph
	trustPolicy := r.currentTrustPolicy()
	authority, err := r.computeGraphAuthority(ctx, graph, trustPolicy)
	if err != nil {
		slog.WarnContext(ctx, hostAuthorityRefreshFailedMessage, slog.Any("error", err))

		return false
	}
	spellingVocabulary := prunedVocabulary(signals.spelling.Frequencies())
	wordFormsVocabulary, wordFormsReady := corpusWordForms(signals.wordForms)
	hostLinkGraph := hostlinks.Graph{
		RowDefinition: hostlinks.HostReferenceRowDefinition,
		LinkedHosts:   hostLinkGraphHosts(signals.hostLinks.incoming),
	}
	checkpoint := r.checkpointWithTrustPolicy(corpussignals.Checkpoint{
		Authority:            authority,
		Citations:            []hostrank.Citation{},
		Graph:                graph,
		Spelling:             spellingVocabulary,
		WordForms:            wordFormsVocabulary,
		WordFormsReady:       wordFormsReady,
		HostLinks:            hostLinkGraph,
		HostLinksReady:       true,
		CompletedAtUnixMilli: r.currentTime().UnixMilli(),
	}, trustPolicy)
	if ctx.Err() != nil {
		return false
	}
	persisted := r.persistCheckpoint(ctx, checkpoint)
	r.acceptCheckpoint(checkpoint, persisted)

	return persisted || r.checkpoints == nil
}

type collectedCorpusSignals struct {
	graph     hostrank.DomainGraph
	spelling  *spellcheck.FrequencySynopsis
	wordForms *spellcheck.FrequencySynopsis
	hostLinks hostLinkAccumulator
}

func (r *corpusSignalRefresh) collectCorpusSignals(
	ctx context.Context,
	pacing *corpusSignalScanPacing,
	repository *corpussignals.CheckpointRepository,
	openErr error,
) (collectedCorpusSignals, error) {
	builder, err := beginCorpusDomainGraph(ctx, repository, openErr)
	if err != nil {
		return collectedCorpusSignals{}, fmt.Errorf("begin domain graph: %w", err)
	}
	signals := collectedCorpusSignals{
		spelling:  spellcheck.NewFrequencySynopsis(spellVocabularyTerms),
		hostLinks: hostLinkAccumulator{incoming: map[string]map[string]hostLinkReference{}},
	}
	if r.includeWordForms {
		signals.wordForms = spellcheck.NewFrequencySynopsis(wordFormsVocabularyTerms)
	}
	droppedLinks := 0
	if err := scanCorpusSignalDocuments(
		ctx,
		r.documents,
		pacing,
		func(doc documentstore.Document) (bool, error) {
			dropped, err := addCorpusGraphPage(ctx, builder, doc)
			droppedLinks += dropped
			if err != nil {
				return false, err
			}
			collectDocumentHostLinks(&signals.hostLinks, doc)
			spellcheck.ObserveTextFrequencies(doc.Title, signals.spelling, signals.wordForms)
			spellcheck.ObserveTextFrequencies(
				doc.ExtractedText,
				signals.spelling,
				signals.wordForms,
			)
			return true, nil
		},
	); err != nil {
		return collectedCorpusSignals{}, err
	}
	graph, err := builder.Finish(ctx)
	if err != nil {
		return collectedCorpusSignals{}, fmt.Errorf("finish domain graph: %w", err)
	}
	signals.graph = graph
	logCorpusGraphDrops(ctx, droppedLinks, builder.Drops())
	return signals, nil
}

func addCorpusGraphPage(
	ctx context.Context,
	builder *corpussignals.DomainGraphBuilder,
	doc documentstore.Document,
) (int, error) {
	citations, dropped := boundedDocumentAuthorityCitations(doc)
	sourceURL := doc.NormalizedURL
	if sourceURL == "" {
		sourceURL = doc.CanonicalURL
	}
	if err := builder.AddPage(ctx, sourceURL, citations); err != nil {
		return dropped, fmt.Errorf("add page to domain graph: %w", err)
	}
	return dropped, nil
}

func corpusWordForms(frequency *spellcheck.FrequencySynopsis) (map[string]int, bool) {
	if frequency == nil {
		return map[string]int{}, false
	}
	return frequency.Frequencies(), true
}

func logCorpusGraphDrops(
	ctx context.Context,
	droppedLinks int,
	drops corpussignals.DomainGraphDrops,
) {
	if droppedLinks+drops.PageTargets+drops.Domains+drops.Votes+drops.Edges == 0 {
		return
	}
	slog.WarnContext(ctx, corpusSignalGraphLimitedMessage,
		slog.Int("documentLinks", droppedLinks),
		slog.Int("pageTargets", drops.PageTargets),
		slog.Int("domainVotes", drops.Domains),
		slog.Int("votes", drops.Votes),
		slog.Int("edges", drops.Edges))
}

func (r *corpusSignalRefresh) publishAuthority(ctx context.Context) {
	if r.hostRank == nil || !r.citationsReady {
		return
	}
	checkpoint := corpussignals.Checkpoint{
		Citations: r.citations, Graph: r.domainGraph, Spelling: r.spellingVocabulary,
		WordForms: r.wordFormsVocabulary, WordFormsReady: r.wordFormsReady,
		HostLinks: r.hostLinkGraph, HostLinksReady: r.hostLinksReady,
		CompletedAtUnixMilli: r.completedAtUnixMilli,
	}
	r.recomputeCheckpointAuthority(ctx, checkpoint)
}

func (r *corpusSignalRefresh) recomputeCheckpointAuthority(
	ctx context.Context,
	checkpoint corpussignals.Checkpoint,
) {
	checkpoint, loaded := r.loadAuthorityGraph(ctx, checkpoint)
	if !loaded {
		return
	}
	trustPolicy := r.currentTrustPolicy()
	table, err := r.checkpointAuthority(ctx, checkpoint, trustPolicy)
	if err != nil {
		slog.WarnContext(ctx, hostAuthorityRefreshFailedMessage, slog.Any("error", err))
		return
	}
	checkpoint.Authority = table
	checkpoint = r.checkpointWithTrustPolicy(checkpoint, trustPolicy)
	persisted := r.persistAuthorityCheckpoint(ctx, checkpoint)
	r.retainAuthorityGraph(checkpoint, persisted)
	r.hostRank.Store(table)
}

func (r *corpusSignalRefresh) loadAuthorityGraph(
	ctx context.Context,
	checkpoint corpussignals.Checkpoint,
) (corpussignals.Checkpoint, bool) {
	repository, durable := r.checkpoints.(*corpussignals.CheckpointRepository)
	if r.domainGraph.Domains != nil || !durable {
		return checkpoint, true
	}
	loaded, found, err := repository.Load(ctx)
	if err != nil || !found {
		slog.WarnContext(ctx, corpusSignalCheckpointLoadFailedMessage, slog.Any("error", err))
		r.scannedInput.recorded = false
		return checkpoint, false
	}
	return loaded, true
}

func (r *corpusSignalRefresh) retainAuthorityGraph(
	checkpoint corpussignals.Checkpoint,
	persisted bool,
) {
	if _, ok := r.checkpoints.(*corpussignals.CheckpointRepository); ok {
		if persisted {
			r.domainGraph = hostrank.DomainGraph{}
		} else {
			r.domainGraph = checkpoint.Graph
		}
	}
	if !persisted && r.checkpoints != nil {
		r.scannedInput.recorded = false
	}
}

func (r *corpusSignalRefresh) computeAuthority(
	ctx context.Context,
	citations []hostrank.Citation,
	policy hosttrust.Policy,
) (hostrank.AuthorityTable, error) {
	table, err := hostrank.ComputeDomainAuthority(ctx, citations, hostrank.DomainOptions{
		TrustedDomains: policy.Domains,
		TrustBlend:     policy.Blend,
	})
	if err != nil {
		return nil, fmt.Errorf("compute host authority: %w", err)
	}

	return table, nil
}

func (r *corpusSignalRefresh) computeGraphAuthority(
	ctx context.Context,
	graph hostrank.DomainGraph,
	policy hosttrust.Policy,
) (hostrank.AuthorityTable, error) {
	table, err := hostrank.ComputeGraphAuthority(ctx, graph, hostrank.DomainOptions{
		TrustedDomains: policy.Domains, TrustBlend: policy.Blend,
	})
	if err != nil {
		return nil, fmt.Errorf("compute host authority: %w", err)
	}
	return table, nil
}

func prunedVocabulary(frequency map[string]int) map[string]int {
	pruned := make(map[string]int, len(frequency))
	for term, count := range frequency {
		if count >= spellMinTermFrequency {
			pruned[term] = count
		}
	}

	return pruned
}

func (r *corpusSignalRefresh) currentTime() time.Time {
	if r.readTime != nil {
		return r.readTime()
	}

	return time.Now()
}

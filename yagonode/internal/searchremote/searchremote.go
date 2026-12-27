package searchremote

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagoproto"
)

const (
	DefaultMaxPeers   = 16
	DefaultRedundancy = 3
	// DefaultConcurrency caps the peer fan-out workers. YaCy queries every
	// selected target at once (RemoteSearch.java starts one thread per peer),
	// so the cap exists only to bound a pathological roster: with a
	// four-worker pool, thirteen targets took four sequential waves of up to
	// three seconds each and the overall budget expired before the later
	// waves even started — every peer reported as timed out (SEARCH-37).
	DefaultConcurrency        = 32
	DefaultPerPeerTimeout     = 1200 * time.Millisecond
	DefaultOverallTimeout     = 2500 * time.Millisecond
	DefaultMinimumPeerAgeDays = 3
	DefaultMinimumPeerRWIs    = 1
	maxPartitionExponent      = 8
	secondaryURLCap           = yagoproto.MaximumSearchURLHashes
	remoteSearchBodyCap       = 512 << 10
)

var (
	errRemoteSearchFailed        = errors.New("remote search failed")
	errRemoteSearchTransport     = errors.New("peer transport failed")
	errRemoteSearchInvalidResult = errors.New("peer returned invalid search response")
)

// PeerSource supplies the candidate peers a remote search may target. Following
// YaCy, these are known senior peers selected from the seed database by DHT
// position — NOT only peers confirmed reachable by a prior hello handshake — so
// a node whose inbound reachability never completes (e.g. behind NAT) can still
// search the network. Unreachable candidates surface as per-peer partial
// failures rather than blocking the search outright.
type PeerSource interface {
	SearchTargetPeers(ctx context.Context) []yagomodel.Seed
}

type PeerReachability interface {
	ConfirmReachable(context.Context, yagomodel.Hash)
	ConfirmUnreachable(context.Context, yagomodel.Hash)
}

type Config struct {
	Client                       *http.Client
	NetworkName                  string
	Peers                        PeerSource
	MaxPeers                     int
	Redundancy                   int
	MinimumPeerAgeDays           int
	MinimumPeerRWIs              int
	PartitionExponent            int
	Concurrency                  int
	PerPeerTimeout               time.Duration
	OverallTimeout               time.Duration
	RandomTargetIndex            func(int) (int, error)
	Weights                      func() RankingWeights
	PreferHTTPS                  bool
	ReputationSnapshots          ReputationSnapshotSource
	ReputationObservations       ReputationObservationSink
	ReputationNetworkGroup       ReputationNetworkGroup
	MaximumNetworkGroupInfluence float64
	ReputationClock              func() time.Time
	SelfSeed                     func(context.Context) yagomodel.Seed
	ExpandWord                   func(string) []string
	NetworkAccess                yagoproto.NetworkAccess
	ObserveReceivedResources     func(context.Context, int)
	Reachability                 PeerReachability
	CacheFirstRounds             bool
}

type searcher struct {
	client                       *http.Client
	networkName                  string
	peers                        PeerSource
	maxPeers                     int
	redundancy                   int
	minimumPeerAgeDays           int
	minimumPeerRWIs              int
	partitionExponent            int
	concurrency                  int
	perPeerTimeout               time.Duration
	overallTimeout               time.Duration
	randomTargetIndex            func(int) (int, error)
	weights                      func() RankingWeights
	preferHTTPS                  bool
	expandWord                   func(string) []string
	reputationSnapshots          ReputationSnapshotSource
	reputationObservations       ReputationObservationSink
	reputationNetworkGroup       ReputationNetworkGroup
	maximumNetworkGroupInfluence float64
	reputationClock              func() time.Time
	selfSeed                     func(context.Context) yagomodel.Seed
	access                       yagoproto.NetworkAccess
	signNetworkForm              func(yagoproto.NetworkAccess, url.Values) error
	observeReceivedResources     func(context.Context, int)
	fetchAdmission               chan struct{}
	morphologyAdmission          chan struct{}
	lifecycle                    *peerLifecycleSession
	reachability                 PeerReachability
	report                       *fanOutReport
	firstRounds                  *firstRoundCache
}

type peerSearchResult struct {
	term               yagomodel.Hash
	peer               yagomodel.Seed
	response           yagoproto.SearchResponse
	evidenceBinding    queryMatchEvidenceBinding
	err                error
	responseBytes      int
	resourcesTruncated bool
	responseIncomplete bool
	wholeQuery         bool
	countDeclared      bool
	cutByNode          bool
	elapsed            time.Duration
}

type peerSearchJob struct {
	term                yagomodel.Hash
	peer                yagomodel.Seed
	request             yagoproto.SearchRequest
	evidenceBinding     queryMatchEvidenceBinding
	morphology          bool
	peerCalls           *outboundCallBudget
	transportAttempts   *outboundCallBudget
	morphologyCalls     *outboundCallBudget
	responseBodyLimit   int
	responseBodyLimited bool
}

type termPeerTargets struct {
	term       yagomodel.Hash
	peers      []yagomodel.Seed
	morphology bool
}

var newRemoteSearchRequest = http.NewRequestWithContext

func NewSearcher(config Config) searchcore.Searcher {
	client := config.Client
	if client == nil {
		client = http.DefaultClient
	}
	var firstRounds *firstRoundCache
	if config.CacheFirstRounds {
		firstRounds = newFirstRoundCache()
	}

	return searcher{
		client:                 client,
		networkName:            config.NetworkName,
		peers:                  config.Peers,
		maxPeers:               positiveOrDefault(config.MaxPeers, DefaultMaxPeers),
		redundancy:             positiveOrDefault(config.Redundancy, DefaultRedundancy),
		minimumPeerAgeDays:     defaultMinimumPeerAgeDays(config.MinimumPeerAgeDays),
		minimumPeerRWIs:        defaultMinimumPeerRWIs(config.MinimumPeerRWIs),
		partitionExponent:      normalizedPartitionExponent(config.PartitionExponent),
		concurrency:            positiveOrDefault(config.Concurrency, DefaultConcurrency),
		perPeerTimeout:         durationOrDefault(config.PerPeerTimeout, DefaultPerPeerTimeout),
		overallTimeout:         durationOrDefault(config.OverallTimeout, DefaultOverallTimeout),
		randomTargetIndex:      randomTargetIndexOrDefault(config.RandomTargetIndex),
		weights:                weightsOrDefault(config.Weights),
		preferHTTPS:            config.PreferHTTPS,
		expandWord:             config.ExpandWord,
		reputationSnapshots:    config.ReputationSnapshots,
		reputationObservations: config.ReputationObservations,
		reputationNetworkGroup: config.ReputationNetworkGroup,
		maximumNetworkGroupInfluence: maximumGroupInfluenceOrDefault(
			config.MaximumNetworkGroupInfluence,
		),
		reputationClock:          reputationClockOrDefault(config.ReputationClock),
		selfSeed:                 config.SelfSeed,
		access:                   config.NetworkAccess,
		signNetworkForm:          yagoproto.NetworkAccess.Sign,
		observeReceivedResources: config.ObserveReceivedResources,
		reachability:             config.Reachability,
		firstRounds:              firstRounds,
	}
}

func (s searcher) Search(
	ctx context.Context,
	req searchcore.Request,
) (response searchcore.Response, _ error) {
	s.report = newFanOutReport()
	s.lifecycle = newPeerLifecycleSession(s.reachability)
	lifecycleContext := ctx
	defer s.lifecycle.flush(context.WithoutCancel(lifecycleContext))
	defer s.report.write(ctx, &response)
	ctx, cancel := s.overallContext(ctx)
	defer cancel()
	s, losses := s.withSelfSeedSnapshot(ctx)
	if losses != nil {
		return searchcore.Response{Request: req, PartialFailures: losses}, nil
	}
	reputation, reputationErr := s.beginReputation(ctx)
	budget := newRemoteQueryBudget()
	words := selectSwarmQueryWords(req.Terms)
	swarmReq := req
	swarmReq.Terms = words.terms

	var answered bool
	if variants := s.swarmMorphologyVariants(swarmReq); len(variants) > 1 {
		response, answered = s.searchVariants(ctx, swarmReq, variants, reputation, budget)
	} else {
		response, answered = s.searchExact(
			ctx,
			swarmReq,
			identityQueryMatchEvidenceBinding(swarmReq.Terms),
			reputation,
			budget,
		)
	}
	response = words.answer(req, response)
	reputation.flush(ctx)
	if reputationErr != nil {
		response.PartialFailures = append(
			response.PartialFailures,
			peerReputationFailure(reputationErr),
		)
	}
	response = finalizeRemoteBudgetFailures(response, budget)
	retractContestedPeerAnswers(response.PartialFailures, answered && ctx.Err() == nil)

	return response, nil
}

func finalizeRemoteBudgetFailures(
	response searchcore.Response,
	budget *remoteQueryBudget,
) searchcore.Response {
	omitted := 0
	if budget != nil {
		omitted = budget.omittedPeerJobs
	}
	failures := make([]searchcore.PartialFailure, 0, len(response.PartialFailures))
	for _, failure := range response.PartialFailures {
		if failure.Source == searchcore.PartialFailureSourceRemoteStage &&
			failure.Diagnostic.Stage == searchcore.FailureStageRemoteStage &&
			failure.Diagnostic.Cause == searchcore.FailureCauseBudget {
			omitted++
			continue
		}
		failures = append(failures, failure)
	}
	if omitted == 0 {
		return response
	}
	failures = append(failures, searchcore.PartialFailure{
		Source: searchcore.PartialFailureSourceRemoteStage,
		Reason: fmt.Sprintf(
			"%d remote search job(s) omitted or truncated by the local budget",
			omitted,
		),
		Diagnostic: searchcore.PartialFailureDiagnostic{
			Stage: searchcore.FailureStageRemoteStage,
			Cause: searchcore.FailureCauseBudget,
		},
	})
	response.PartialFailures = failures

	return response
}

func peerReputationFailure(err error) searchcore.PartialFailure {
	return searchcore.PartialFailure{
		Source: searchcore.PartialFailureSourcePeerReputation,
		Reason: err.Error(),
		Diagnostic: searchcore.PartialFailureDiagnostic{
			Stage: searchcore.FailureStagePeerReputation,
			Cause: searchcore.FailureCauseFor(err),
		},
	}
}

func (s searcher) searchExact(
	ctx context.Context,
	req searchcore.Request,
	evidenceBinding queryMatchEvidenceBinding,
	reputation *reputationSession,
	budget *remoteQueryBudget,
) (searchcore.Response, bool) {
	hashes := termHashes(req.Terms)
	if len(hashes) == 0 {
		// The DHT is a word-hash lookup, so a query carrying no words gives it
		// nothing to ask. ParseTextQuery consumes site:, inurl: and tld: as
		// modifiers, so "site:example.com" arrives here termless -- a legitimate
		// query, not a fault. Reporting it as a lost peer made an empty answer
		// carry Retry-After and, on the Tavily surface, HTTP 503, advising a retry
		// that cannot change anything.
		return searchcore.Response{
			Request: req,
			PartialFailures: []searchcore.PartialFailure{{
				Source: searchcore.PartialFailureSourceQueryShape,
				Reason: noQueryTermsReason,
				Diagnostic: searchcore.PartialFailureDiagnostic{
					Stage: searchcore.FailureStageQueryShape,
					Cause: searchcore.FailureCauseNoTarget,
				},
			}},
		}, false
	}
	key := firstRoundKey(req, s.networkName, evidenceBinding)
	round, recalled := s.firstRounds.recall(key)
	if recalled {
		s.report.firstRoundCached = true
		reputation = reputation.withoutObservations()
		budget.chargeRecalledRows(round.results)
	} else {
		round = s.askFirstRound(ctx, req, evidenceBinding, reputation, budget)
		if ctx.Err() == nil {
			s.firstRounds.keep(key, round)
		}
	}
	if len(round.results) == 0 {
		return searchcore.Response{Request: req, PartialFailures: round.failures}, false
	}
	answers := s.queryPeerJobsWithinBudget(ctx, round.pending, budget)
	s.firstRounds.complete(key, round, answers)
	resp, answered := s.responseWithinBudget(
		ctx,
		req,
		slices.Concat(round.results, answers),
		reputation,
		budget,
	)
	resp.PartialFailures = slices.Concat(round.failures, resp.PartialFailures)

	return resp, answered
}

func (s searcher) askFirstRound(
	ctx context.Context,
	req searchcore.Request,
	evidenceBinding queryMatchEvidenceBinding,
	reputation *reputationSession,
	budget *remoteQueryBudget,
) firstRound {
	hashes := termHashes(req.Terms)
	peers, noPeersReason := s.remotePeers(ctx, hashes)
	if len(peers) == 0 {
		// Unlike a termless query, this one had something to ask and no one to
		// ask it of. A node with no reachable targets genuinely lacks the swarm's
		// coverage, so this stays a lost source.
		return firstRound{failures: []searchcore.PartialFailure{{
			Source: searchcore.PartialFailureSourceRemoteYaCy,
			Reason: noPeersReason,
			Diagnostic: searchcore.PartialFailureDiagnostic{
				Stage: searchcore.FailureStageRemoteSearch,
				Cause: searchcore.FailureCauseNoTarget,
			},
		}}}
	}

	// Primary search: send every query word hash to the selected DHT targets in a
	// single request so each peer performs the AND-intersection over its own index
	// and returns documents matching all words. This mirrors YaCy's primary remote
	// search (search.java searchConjunction) and is the main result source for
	// both single- and multi-word queries.
	results := s.queryPeers(ctx, peers, req, evidenceBinding, budget)

	// For multi-word queries also run the index-abstract secondary search, which
	// recovers documents whose matching words are held by different peers (no
	// single peer holds all words). It is a best-effort enhancement layered on top
	// of the primary results, not a replacement for them.
	jobs, failures := s.secondRoundJobs(ctx, req, secondaryRetrievalPlan{
		exactTerms:     hashes,
		evidenceTerms:  evidenceBinding.wireRequirements,
		primaryResults: results,
		reputation:     reputation,
		budget:         budget,
	})
	for index := range results {
		results[index].response.IndexAbstract = nil
	}

	return firstRound{
		results:    results,
		failures:   failures,
		pending:    jobs,
		finishedAt: time.Now(),
	}
}

func (s searcher) swarmMorphologyVariants(req searchcore.Request) []string {
	if s.expandWord == nil || len(req.Terms) != 1 {
		return nil
	}

	return boundedObservedForms(req.Terms[0], s.expandWord(req.Terms[0]))
}

// searchVariants runs the exact conjunctive search once per surface variant of a
// single-word query and fuses the passes by reciprocal rank, so a document
// indexed under any inflection contributes while the base form keeps top rank.
// Each variant is wire-compatible: its hash is an ordinary exact-word hash.
func (s searcher) searchVariants(
	ctx context.Context,
	req searchcore.Request,
	variants []string,
	reputation *reputationSession,
	budget *remoteQueryBudget,
) (searchcore.Response, bool) {
	lists := make([][]searchcore.Result, 0, len(variants))
	failures := make([]searchcore.PartialFailure, 0, len(variants))
	answered := true
	for index, variant := range variants {
		if ctx.Err() != nil {
			// The remaining passes never ran, and a fusion missing them is not the
			// whole answer. Reported by nobody, a truncated fusion carried no
			// failure at all, so an empty one satisfied UnprovenZero as a truthful
			// zero and the session layer could store it as a complete result set.
			failures = append(failures, skippedVariantsFailure(variants[index:], ctx.Err()))
			answered = false

			break
		}
		variantReq := req
		variantReq.Terms = []string{variant}
		variantReq.Query = variant
		resp, variantAnswered := s.searchExact(
			ctx,
			variantReq,
			singleWordMorphologyQueryMatchEvidenceBinding(variant, req.Terms[0]),
			reputation,
			budget,
		)
		answered = answered && variantAnswered
		lists = append(lists, resp.Results)
		failures = append(failures, resp.PartialFailures...)
	}

	fused := fuseRemoteVariantRankings(lists)
	// Fusion deduplicates across the variant passes, so the fused length is the
	// honest total; summing per-variant totals would double-count documents
	// indexed under several inflections.
	total := len(fused)
	if len(fused) > req.Limit && req.Limit > 0 {
		fused = fused[:req.Limit]
	}

	return searchcore.Response{
		Request:         req,
		TotalResults:    total,
		Results:         fused,
		PartialFailures: failures,
	}, answered
}

// noQueryTermsReason explains a DHT fan-out that never had a word hash to send.
const noQueryTermsReason = "no query terms"

// skippedVariantsFailure names the morphology passes the swarm deadline cut.
// The cause is this node's own deadline or its caller's cancellation, never the
// swarm's, so it is attributed to the local remote stage.
func skippedVariantsFailure(skipped []string, cause error) searchcore.PartialFailure {
	return searchcore.PartialFailure{
		Source: searchcore.PartialFailureSourceRemoteStage,
		Reason: fmt.Sprintf(
			"%d query variant(s) skipped before completion: %s",
			len(skipped),
			cause,
		),
		Diagnostic: searchcore.PartialFailureDiagnostic{
			Stage: searchcore.FailureStageRemoteStage,
			Cause: searchcore.FailureCauseFor(cause),
		},
	}
}

func (s searcher) overallContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, s.overallTimeout)
}

func (s searcher) remotePeers(
	ctx context.Context,
	hashes []yagomodel.Hash,
) ([]yagomodel.Seed, string) {
	if s.peers == nil {
		return nil, "no peer source configured"
	}
	peers := s.peers.SearchTargetPeers(ctx)
	if len(peers) == 0 {
		return nil, "no known peers"
	}

	selected, err := selectDHTSearchPeers(hashes, peers, dhtSearchPeerConfig{
		maxPeers:           s.maxPeers,
		redundancy:         s.redundancy,
		minimumPeerAgeDays: s.minimumPeerAgeDays,
		minimumPeerRWIs:    s.minimumPeerRWIs,
		partitionExponent:  s.partitionExponent,
		randomTargetIndex:  s.randomTargetIndex,
	})
	if err != nil {
		return nil, err.Error()
	}
	if len(selected) == 0 {
		return nil, "no dht search targets"
	}

	return selected, ""
}

func (s searcher) queryPeers(
	ctx context.Context,
	peers []yagomodel.Seed,
	req searchcore.Request,
	evidenceBinding queryMatchEvidenceBinding,
	budget *remoteQueryBudget,
) []peerSearchResult {
	searchReq := remoteSearchRequest(req, s.networkName, s.perPeerTimeout)
	evidenceBinding.request(&searchReq)
	jobs := make([]peerSearchJob, 0, len(peers))
	for _, peer := range peers {
		jobs = append(jobs, peerSearchJob{
			peer:            peer,
			request:         searchReq,
			evidenceBinding: evidenceBinding,
		})
	}

	return wholeQueryPeerResults(s.queryPeerJobsWithinBudget(ctx, jobs, budget))
}

func (s searcher) queryPeerJob(
	ctx context.Context,
	job peerSearchJob,
) peerSearchResult {
	if job.responseBodyLimited && job.responseBodyLimit == 0 {
		return peerSearchResult{
			term: job.term,
			peer: job.peer,
			err:  errRemoteSearchBudgetExhausted,
		}
	}
	if job.morphology {
		release, err := enterRemoteSearchAdmission(ctx, s.morphologySearchAdmission())
		if err != nil {
			return peerSearchResult{
				term: job.term,
				peer: job.peer,
				err:  err,
			}
		}
		defer release()
	}
	peerCtx, cancel := context.WithTimeout(ctx, s.perPeerTimeout)
	defer cancel()

	responseBodyLimit := remoteSearchBodyCap
	if job.responseBodyLimited {
		responseBodyLimit = job.responseBodyLimit
	}
	resp, responseBytes, err := s.sendRemoteSearchWithinLimit(
		peerCtx,
		job.peer,
		job.request,
		remoteSearchRequestLimits{
			responseBodyLimit: responseBodyLimit,
			transportAttempts: job.transportAttempts,
			callBudgets:       []*outboundCallBudget{job.morphologyCalls, job.peerCalls},
		},
	)
	return peerSearchResult{
		term:            job.term,
		peer:            job.peer,
		response:        resp.response,
		evidenceBinding: job.evidenceBinding.negotiated(job.request),
		err:             err,
		cutByNode:       nodeCutPeerCall(ctx, err),
		responseBytes:   responseBytes,
		countDeclared:   resp.countDeclared,
	}
}

func (s searcher) termTargets(
	ctx context.Context,
	terms []yagomodel.Hash,
) ([]termPeerTargets, []searchcore.PartialFailure) {
	targets := make([]termPeerTargets, 0, len(terms))
	var failures []searchcore.PartialFailure
	for _, term := range terms {
		peers, reason := s.remotePeers(ctx, []yagomodel.Hash{term})
		if len(peers) == 0 {
			failures = append(failures, searchcore.PartialFailure{
				Source: searchcore.PartialFailureSourceRemoteYaCy,
				Reason: fmt.Sprintf("no dht search targets for %s: %s", term, reason),
				Diagnostic: searchcore.PartialFailureDiagnostic{
					Stage: searchcore.FailureStageRemoteSearch,
					Cause: searchcore.FailureCauseNoTarget,
				},
			})
			continue
		}
		targets = append(targets, termPeerTargets{term: term, peers: peers})
	}

	return targets, failures
}

func abstractSearchJobs(
	req searchcore.Request,
	targets []termPeerTargets,
	networkName string,
	perPeerTimeout time.Duration,
) []peerSearchJob {
	var jobs []peerSearchJob
	maximumPeers := 0
	for _, target := range targets {
		maximumPeers = max(maximumPeers, len(target.peers))
	}
	for peerPosition := range maximumPeers {
		for _, target := range targets {
			if peerPosition >= len(target.peers) {
				continue
			}
			searchReq := abstractRemoteSearchRequest(req, target.term, networkName, perPeerTimeout)
			jobs = append(jobs, peerSearchJob{
				term:       target.term,
				peer:       target.peers[peerPosition],
				request:    searchReq,
				morphology: target.morphology,
			})
		}
	}

	return jobs
}

func intersectTermAbstracts(
	terms []yagomodel.Hash,
	abstracts map[yagomodel.Hash]map[yagomodel.Hash]struct{},
) []yagomodel.Hash {
	first := abstracts[terms[0]]
	if len(first) == 0 {
		return nil
	}
	intersection := make(map[yagomodel.Hash]struct{}, len(first))
	for hash := range first {
		intersection[hash] = struct{}{}
	}
	for _, term := range terms[1:] {
		next := abstracts[term]
		if len(next) == 0 {
			return nil
		}
		for hash := range intersection {
			if _, ok := next[hash]; !ok {
				delete(intersection, hash)
			}
		}
	}

	return sortedHashes(intersection)
}

func sortedHashes(hashes map[yagomodel.Hash]struct{}) []yagomodel.Hash {
	out := make([]yagomodel.Hash, 0, len(hashes))
	for hash := range hashes {
		out = append(out, hash)
	}
	slices.SortFunc(out, func(a, b yagomodel.Hash) int {
		return strings.Compare(a.String(), b.String())
	})

	return out
}

func limitSecondaryURLs(
	req searchcore.Request,
	urls []yagomodel.Hash,
) []yagomodel.Hash {
	limit := req.Offset + req.Limit
	if limit <= 0 {
		limit = searchcore.DefaultPublicLimit
	}
	if limit > secondaryURLCap {
		limit = secondaryURLCap
	}
	if len(urls) <= limit {
		return urls
	}

	return urls[:limit]
}

func (s searcher) response(
	ctx context.Context,
	req searchcore.Request,
	results []peerSearchResult,
	reputation *reputationSession,
) searchcore.Response {
	response, _ := s.responseWithinBudget(ctx, req, results, reputation, newRemoteQueryBudget())

	return response
}

func (s searcher) responseWithinBudget(
	ctx context.Context,
	req searchcore.Request,
	results []peerSearchResult,
	reputation *reputationSession,
	budget *remoteQueryBudget,
) (searchcore.Response, bool) {
	var resp searchcore.Response
	resp.Request = req
	scorer := newRemoteScorer(req.Terms, s.weights())
	peerOrder := make([]string, 0, len(results))
	peerResults := make(map[string][]searchcore.Result, len(results))
	peerSeeds := make(map[string]yagomodel.Seed, len(results))
	orderedResults := orderedPeerSearchResults(results)
	var authors []peerAuthorGroup
	var answers peerAnswerAvailability
	for _, result := range orderedResults {
		if result.err != nil {
			chargeFailedPeerCall(reputation, result)
			resp.PartialFailures = answers.appendFailure(
				resp.PartialFailures,
				result,
				result.err,
			)
			continue
		}
		normalized, err := searchResultsWithNegotiatedEvidenceWithinBudget(
			ctx,
			negotiatedSearchResults{
				request:         req,
				rows:            result.response.Resources,
				evidence:        result.response.ResourceEvidence,
				evidenceBinding: result.evidenceBinding,
				scorer:          scorer,
				budget:          budget,
				deferAuthors:    true,
			},
		)
		if err != nil {
			if !errors.Is(err, errRemoteSearchDecodedBudgetExhausted) {
				reputation.record(result.peer, observationOutcome(nil, true))
			}
			resp.PartialFailures = answers.appendFailure(resp.PartialFailures, result, err)
			result.err = err
			s.report.observe(result)
			continue
		}
		invalid := peerAnswerInvalid(req, result, len(languageFiltered(req, normalized)))
		reputation.record(result.peer, observationOutcome(nil, invalid))
		answers.observeAnswer(result, invalid)
		if result.resourcesTruncated {
			budget.omittedPeerJobs++
		}
		if len(normalized) == 0 {
			continue
		}
		identity := peerRankingIdentity(result.peer)
		if _, found := peerSeeds[identity]; !found {
			peerOrder = append(peerOrder, identity)
			peerSeeds[identity] = result.peer
		}
		authors = append(authors, peerAuthorGroup{
			identity: identity,
			rows:     result.response.Resources,
			results:  normalized,
		})
	}
	peerResultsWithAuthors(ctx, req, authors, budget, peerResults)
	answers.markAnsweredFailures(resp.PartialFailures)
	fused, reputationErr := fusedPeerResponseResults(
		reputation,
		peerOrder,
		peerResults,
		peerSeeds,
	)
	if reputationErr != nil {
		resp.PartialFailures = append(resp.PartialFailures, peerReputationFailure(reputationErr))
	}
	// The honest remote total is the verified, deduplicated rows actually in
	// hand, not the peers' claimed join counts: an unverifiable claim must not
	// inflate the result counter or fabricate result pages.
	resp.TotalResults = len(fused)
	resp.Results = offsetResults(fused, req.Offset, req.Limit)

	return resp, answers.answered
}

func dedupeSearchResults(results []searchcore.Result) []searchcore.Result {
	out := make([]searchcore.Result, 0, len(results))
	positions := make(map[string]int, len(results))
	for _, result := range results {
		identity := remoteResultIdentity(result)
		position, found := positions[identity]
		if found {
			out[position] = mergedRemoteResultPayload(out[position], result)
			continue
		}
		positions[identity] = len(out)
		out = append(out, result)
	}

	return out
}

func remoteResultIdentity(result searchcore.Result) string {
	if result.URLHash != "" {
		return "hash:" + result.URLHash
	}

	return "url:" + result.URL
}

// peerFailure names the cause of a failed peer call. A call this node cut
// itself -- its own outbound response budget, or its own admission gate --
// is not the peer's doing, and may have been cut before the peer was ever
// reached. Naming the peer there makes the console and peerSearchFailureTotal
// count a healthy peer as failing whenever this node is busy, so a local cut
// is attributed to the local remote stage instead.
func peerFailure(peer yagomodel.Seed, err error) searchcore.PartialFailure {
	if locallyCutRemoteCall(err) {
		return searchcore.PartialFailure{
			Source: searchcore.PartialFailureSourceRemoteStage,
			Reason: err.Error(),
			Diagnostic: searchcore.PartialFailureDiagnostic{
				Stage: searchcore.FailureStageRemoteStage,
				Cause: remoteSearchFailureCause(err),
			},
		}
	}
	source := peer.Hash.String()
	if source == "" {
		source = searchcore.PartialFailureSourceRemoteYaCy
	}

	return searchcore.PartialFailure{
		Source: source,
		Reason: err.Error(),
		Diagnostic: searchcore.PartialFailureDiagnostic{
			Stage: searchcore.FailureStageRemotePeer,
			Cause: remoteSearchFailureCause(err),
		},
	}
}

func remoteSearchFailureCause(err error) searchcore.FailureCause {
	if errors.Is(err, errRemoteSearchBudgetExhausted) ||
		errors.Is(err, errRemoteSearchDecodedBudgetExhausted) {
		return searchcore.FailureCauseBudget
	}

	return searchcore.FailureCauseFor(err)
}

// locallyCutRemoteCall reports that this node, not the peer, ended the call.
func locallyCutRemoteCall(err error) bool {
	return errors.Is(err, errRemoteSearchBudgetExhausted) ||
		errors.Is(err, errRemoteSearchDecodedBudgetExhausted) ||
		errors.Is(err, errRemoteSearchAdmissionCanceled)
}

func searchResultsWithinBudget(
	ctx context.Context,
	req searchcore.Request,
	rows []yagomodel.URIMetadataRow,
	scorer remoteScorer,
	budget *remoteQueryBudget,
) ([]searchcore.Result, error) {
	return searchResultsWithEvidenceWithinBudget(ctx, evidenceSearchResults{
		request: req,
		rows:    rows,
		scorer:  scorer,
		budget:  budget,
	})
}

type evidenceSearchResults struct {
	request  searchcore.Request
	rows     []yagomodel.URIMetadataRow
	evidence map[yagomodel.Hash]yagoproto.QueryMatchEvidence
	scorer   remoteScorer
	budget   *remoteQueryBudget
}

func searchResultsWithEvidenceWithinBudget(
	ctx context.Context,
	input evidenceSearchResults,
) ([]searchcore.Result, error) {
	return searchResultsWithNegotiatedEvidenceWithinBudget(ctx, negotiatedSearchResults{
		request:         input.request,
		rows:            input.rows,
		evidence:        input.evidence,
		evidenceBinding: identityQueryMatchEvidenceBinding(queryMatchEvidenceTerms(input.request)),
		scorer:          input.scorer,
		budget:          input.budget,
	})
}

func queryMatchEvidenceTerms(request searchcore.Request) []string {
	if len(request.Terms) != 0 {
		return request.Terms
	}

	return strings.Fields(request.Query)
}

type negotiatedSearchResults struct {
	request         searchcore.Request
	rows            []yagomodel.URIMetadataRow
	evidence        map[yagomodel.Hash]yagoproto.QueryMatchEvidence
	evidenceBinding queryMatchEvidenceBinding
	scorer          remoteScorer
	budget          *remoteQueryBudget
	deferAuthors    bool
}

func searchResultsWithNegotiatedEvidenceWithinBudget(
	ctx context.Context,
	input negotiatedSearchResults,
) ([]searchcore.Result, error) {
	rows := cappedPeerRows(input.rows, input.request.Offset+input.request.Limit)
	results := make([]searchcore.Result, 0, len(rows))
	for i, row := range rows {
		result, err := searchResultWithoutAuthorWithinBudget(ctx, input.request, row, input.budget)
		if err != nil {
			return nil, err
		}
		result = resultWithQueryMatchEvidenceBinding(
			input.evidenceBinding,
			result,
			input.evidence,
		)
		result.Score = input.scorer.score(result, i, len(rows))
		result.Evidence = searchcore.NewRankingEvidence(
			searchcore.RankingSignalValue{
				Signal: searchcore.SignalRetrievalScore,
				Value:  result.Score,
			},
			searchcore.RankingSignalValue{
				Signal: searchcore.SignalRemoteRank,
				Value:  float64(i + 1),
			},
			searchcore.RankingSignalValue{
				Signal: searchcore.SignalPeerSupport,
				Value:  1,
			},
		)
		results = append(results, result)
	}
	if !input.deferAuthors {
		retainPeerAuthors(ctx, []peerAuthorGroup{{rows: rows, results: results}}, input.budget)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return rankRemoteResults(languageFiltered(input.request, results)), nil
	}

	return results, nil
}

func searchResult(
	ctx context.Context,
	row yagomodel.URIMetadataRow,
) (searchcore.Result, error) {
	return searchResultWithinBudget(ctx, searchcore.Request{}, row, newRemoteQueryBudget())
}

func searchResultWithinBudget(
	ctx context.Context,
	req searchcore.Request,
	row yagomodel.URIMetadataRow,
	budget *remoteQueryBudget,
) (searchcore.Result, error) {
	result, err := searchResultWithoutAuthorWithinBudget(ctx, req, row, budget)
	if err != nil {
		return searchcore.Result{}, err
	}
	result.Author = decodedPeerAuthorWithinBudget(ctx, row, budget)
	if err := ctx.Err(); err != nil {
		return searchcore.Result{}, err
	}

	return result, nil
}

func searchResultWithoutAuthorWithinBudget(
	ctx context.Context,
	req searchcore.Request,
	row yagomodel.URIMetadataRow,
	budget *remoteQueryBudget,
) (searchcore.Result, error) {
	hash, err := validatedRemoteResourceURLHash(row)
	if err != nil {
		return searchcore.Result{}, fmt.Errorf("%w: %w", errRemoteSearchInvalidResult, err)
	}
	rawURL, err := decodedMetadataPropertyWithinBudget(
		ctx,
		row,
		yagomodel.URLMetaURL,
		remoteMetadataURLByteLimit,
		budget,
	)
	if err != nil {
		return searchcore.Result{}, err
	}
	title, err := decodedMetadataPropertyWithinBudget(
		ctx, row, yagomodel.URLMetaColDescription, remoteMetadataTitleByteLimit, budget,
	)
	if err != nil {
		return searchcore.Result{}, err
	}
	parsed, _ := url.Parse(rawURL)
	host, pathValue, file := parsedURLParts(parsed)
	if title == "" {
		title = rawURL
	}
	language, err := boundedRowLanguage(row, budget)
	if err != nil {
		return searchcore.Result{}, err
	}

	return searchcore.Result{
		Title:         title,
		URL:           rawURL,
		DisplayURL:    displayURL(host, pathValue),
		Snippet:       title,
		Source:        searchcore.SourceRemote,
		Host:          host,
		Path:          pathValue,
		File:          file,
		URLHash:       hash.String(),
		Size:          metadataSize(row),
		Date:          peerRowDate(row, time.Now()),
		ContentDomain: req.ContentDomain,
		Language:      language,
	}, nil
}

func parsedURLParts(parsed *url.URL) (string, string, string) {
	if parsed == nil {
		return "", "", ""
	}
	pathValue := parsed.EscapedPath()
	file := path.Base(parsed.Path)
	if file == "." || file == "/" || strings.HasSuffix(parsed.Path, "/") {
		file = ""
	}

	return parsed.Hostname(), pathValue, file
}

func displayURL(host, pathValue string) string {
	if host == "" {
		return pathValue
	}

	return host + pathValue
}

func metadataSize(row yagomodel.URIMetadataRow) int {
	size, _ := strconv.Atoi(row.Properties["size"])

	return size
}

func offsetResults(results []searchcore.Result, offset int, limit int) []searchcore.Result {
	if offset >= len(results) {
		return nil
	}
	end := offset + limit
	if end > len(results) {
		end = len(results)
	}

	return results[offset:end]
}

func positiveOrDefault(value int, fallback int) int {
	if value > 0 {
		return value
	}

	return fallback
}

func durationOrDefault(value time.Duration, fallback time.Duration) time.Duration {
	if value > 0 {
		return value
	}

	return fallback
}

func defaultMinimumPeerAgeDays(value int) int {
	if value != 0 {
		return value
	}

	return DefaultMinimumPeerAgeDays
}

func defaultMinimumPeerRWIs(value int) int {
	if value != 0 {
		return value
	}

	return DefaultMinimumPeerRWIs
}

func normalizedPartitionExponent(value int) int {
	if value < 0 {
		return 0
	}
	if value > maxPartitionExponent {
		return maxPartitionExponent
	}

	return value
}

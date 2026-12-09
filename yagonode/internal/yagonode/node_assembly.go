package yagonode

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/adminui"
	"github.com/D4rk4/yago/yagonode/internal/clickcapture"
	"github.com/D4rk4/yago/yagonode/internal/crawlbroker"
	"github.com/D4rk4/yago/yagonode/internal/crawling"
	"github.com/D4rk4/yago/yagonode/internal/crawlurls"
	"github.com/D4rk4/yago/yagonode/internal/dhtexchange"
	"github.com/D4rk4/yago/yagonode/internal/documentsearch"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/events"
	"github.com/D4rk4/yago/yagonode/internal/eviction"
	"github.com/D4rk4/yago/yagonode/internal/hostlinks"
	"github.com/D4rk4/yago/yagonode/internal/hostrank"
	"github.com/D4rk4/yago/yagonode/internal/hosttrust"
	"github.com/D4rk4/yago/yagonode/internal/httpguard"
	"github.com/D4rk4/yago/yagonode/internal/judgments"
	"github.com/D4rk4/yago/yagonode/internal/landiscovery"
	"github.com/D4rk4/yago/yagonode/internal/metrics"
	"github.com/D4rk4/yago/yagonode/internal/nodeidentity"
	"github.com/D4rk4/yago/yagonode/internal/nodestatus"
	"github.com/D4rk4/yago/yagonode/internal/peerannouncement"
	"github.com/D4rk4/yago/yagonode/internal/peerbirth"
	"github.com/D4rk4/yago/yagonode/internal/peerblock"
	"github.com/D4rk4/yago/yagonode/internal/peernews"
	"github.com/D4rk4/yago/yagonode/internal/peerroster"
	"github.com/D4rk4/yago/yagonode/internal/portaltheme"
	"github.com/D4rk4/yago/yagonode/internal/publicratelimit"
	"github.com/D4rk4/yago/yagonode/internal/rankingmodel"
	"github.com/D4rk4/yago/yagonode/internal/rankingprofile"
	"github.com/D4rk4/yago/yagonode/internal/remotecrawl"
	"github.com/D4rk4/yago/yagonode/internal/rwi"
	"github.com/D4rk4/yago/yagonode/internal/rwibackfill"
	"github.com/D4rk4/yago/yagonode/internal/safetymodel"
	"github.com/D4rk4/yago/yagonode/internal/searchactivity"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchdemand"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
	"github.com/D4rk4/yago/yagonode/internal/searchlocal"
	"github.com/D4rk4/yago/yagonode/internal/spellcheck"
	"github.com/D4rk4/yago/yagonode/internal/tavilyapi"
	"github.com/D4rk4/yago/yagonode/internal/transfertally"
	"github.com/D4rk4/yago/yagonode/internal/urldenylist"
	"github.com/D4rk4/yago/yagonode/internal/urlmeta"
	"github.com/D4rk4/yago/yagonode/internal/vault"
	"github.com/D4rk4/yago/yagonode/internal/wordforms"
)

type node struct {
	peerMux         *http.ServeMux
	publicMux       http.Handler
	readiness       http.Handler
	indexStats      http.Handler
	searchExplain   *searchExplainEndpoint
	searchRanking   http.Handler
	searchTune      http.Handler
	searchModel     http.Handler
	searchTrain     http.Handler
	searchRollback  http.Handler
	safetyModel     http.Handler
	safetyTrain     http.Handler
	safetyRollback  http.Handler
	judgmentsAPI    http.Handler
	hostTrustAPI    http.Handler
	rankingConsole  adminui.RankingSource
	report          nodestatus.Report
	searcher        searchcore.Searcher
	suggest         searchcore.Searcher
	index           searchindex.SearchIndex
	docScan         documentstore.StoredDocuments
	redirectPurge   redirectCorpusPurge
	anchorRefresh   documentstore.InboundAnchorDocumentRefresher
	activity        *searchactivity.Tracker
	searchDemand    *searchdemand.Store
	hostRank        *hostrank.Holder
	hostTrust       *hosttrust.Catalog
	spell           *spellcheck.Holder
	wordForms       *wordforms.Holder
	swarmMorph      bool
	corpusPass      *corpusSignalRefresh
	indexAdmin      *indexAdminController
	postings        rwi.PostingIndex
	urlDirectory    urlmeta.URLDirectory
	roster          peerroster.Roster
	rosterVault     peerRosterStorage
	news            *peernews.Pool
	sweeper         eviction.Sweeper
	announcer       peerannouncement.Announcer
	lanBeacon       *landiscovery.Beacon
	crawl           crawlProcess
	dht             dhtOutboundProcess
	vault           *vault.Vault
	toggles         *runtimeToggles
	client          *http.Client
	peerBlock       *peerblock.Store
	denylist        *urldenylist.Store
	clicks          *clickcapture.Store
	identity        nodeidentity.Identity
	theme           *portaltheme.Theme
	peerEvents      *peerReputationObserver
	peerLifecycle   *nodePeerLifecycle
	storagePressure *yagocrawlcontract.StoragePressureGate
	transferTally   *transfertally.Tally
	peerType        localPeerClassification
	rwiBackfill     *rwibackfill.Backfill
}

type nodeTelemetry struct {
	dhtOutbound        dhtexchange.DistributionObserver
	dhtInbound         *metrics.DHTInboundMetrics
	peer               *metrics.PeerMetrics
	search             *metrics.SearchMetrics
	crawl              *metrics.CrawlMetrics
	indexWrites        *metrics.SearchIndexWriteMetrics
	ingestStages       *metrics.IngestStageMetrics
	crawlRuns          *metrics.CrawlRunMetrics
	remoteCrawl        *metrics.RemoteCrawlMetrics
	recorder           *events.Recorder
	searchAuthorizer   tavilyapi.ScopeAuthorizer
	crawlKeyAuthorizer func(context.Context, string) bool
	toggles            *runtimeToggles
	saturation         *metrics.SaturationMetrics
	registry           prometheus.Registerer
	storagePressure    *yagocrawlcontract.StoragePressureGate
}

var (
	openRuntimeNodeStorage      = openNodeStorage
	openRuntimePeerBirthDate    = peerbirth.Open
	openRuntimePeerNews         = peernews.Open
	openRuntimeTransferTally    = transfertally.Open
	assembleRuntimePeerExchange = func(exchange peerExchange) (peerExchangeRuntime, error) {
		return exchange.assemble()
	}
	buildRuntimeDHTOutbound = buildDHTOutboundRuntime
	buildRuntimeCrawl       = func(
		ctx context.Context,
		config crawlConfig,
		identity nodeidentity.Identity,
		storage nodeStorage,
		storageVault *vault.Vault,
	) (crawlProcess, error) {
		runtime, err := buildCrawlRuntime(ctx, config, identity, storage, storageVault)
		if runtime == nil || err != nil {
			return nil, err
		}

		return runtime, nil
	}
	buildRuntimeCrawlWithExchange = func(
		ctx context.Context,
		config crawlConfig,
		identity nodeidentity.Identity,
		storage nodeStorage,
		storageVault *vault.Vault,
		exchange crawlbroker.CrawlerDataExchangeConfig,
	) (crawlProcess, error) {
		runtime, err := buildCrawlRuntime(ctx, config, identity, storage, storageVault, exchange)
		if runtime == nil || err != nil {
			return nil, err
		}

		return runtime, nil
	}
)

// newNodeWireMux builds the peer-protocol mux and its guarded wire router, and
// mounts the peer landing page on the mux root, keeping assembleNode within its
// length budget. The landing's exact-match "/{$}" route is order-independent of
// the /yacy/* wire handlers mounted afterwards.
func newNodeWireMux(
	config nodeConfig,
	report nodestatus.Report,
) (*http.ServeMux, httpguard.WireRouter) {
	mux := http.NewServeMux()
	mountPeerLanding(mux)

	return mux, httpguard.NewWireRouter(mux, newRuntimeWireGate(config, report))
}

func assembleNode(
	ctx context.Context,
	config nodeConfig,
	vault *vault.Vault,
	client *http.Client,
	telemetry nodeTelemetry,
) (_ node, err error) {
	identity, storage, err := openNodeCore(ctx, config, vault, telemetry.storagePressure)
	if err != nil {
		return node{}, err
	}
	defer closeIndexOnFailure(storage.searchIndex, &err)
	storage = storageWithGrowthAdmission(storage, telemetry.storagePressure)
	remoteCrawl, err := openNodeRemoteCrawlBroker(config, vault, storage, telemetry)
	if err != nil {
		return node{}, err
	}
	peerWire, err := assembleNodePeerWire(nodePeerWireInput{
		ctx: ctx, config: config, vault: vault, identity: identity,
		storage: storage, telemetry: telemetry, remoteCrawl: remoteCrawl,
	})
	if err != nil {
		return node{}, err
	}
	assembledLifecycle := false
	defer func() {
		if !assembledLifecycle {
			peerWire.close()
		}
	}()
	seedlistClient, peerClient := nodePeerClients(config, client)
	hostLinkSnapshot := hostlinks.NewSnapshotHolder()
	exchange, err := assembleNodePeerExchange(nodePeerExchangeInput{
		config: config, vault: vault, client: peerClient, identity: identity,
		telemetry: telemetry, peerWire: peerWire, host: hostLinkSnapshot,
	})
	if err != nil {
		return node{}, err
	}
	exchange.externalReachabilityEvidence = peerWire.reachability
	surfaces, err := assembleNodeSurfaces(assembleSurfacesInput{
		ctx:                          ctx,
		config:                       config,
		vault:                        vault,
		client:                       client,
		peerClient:                   peerClient,
		storage:                      storage,
		roster:                       peerWire.roster,
		identity:                     identity,
		report:                       peerWire.report,
		tally:                        peerWire.tally,
		telemetry:                    telemetry,
		toggles:                      telemetry.toggles,
		hostLinks:                    hostLinkSnapshot,
		remoteCrawl:                  remoteCrawl,
		peerLifecycle:                peerWire.lifecycle,
		externalReachabilityEvidence: exchange.externalReachabilityEvidence,
	})
	if err != nil {
		return node{}, err
	}
	backfill, err := openRuntimeNodeRWIBackfill(vault, storage)
	if err != nil {
		return node{}, err
	}
	assembled := completeNodeAssembly(nodeAssemblyCompletion{
		config: config, telemetry: telemetry, identity: identity, storage: storage,
		mux: peerWire.mux, exchange: exchange, surfaces: surfaces, report: peerWire.report,
		roster: peerWire.roster, news: peerWire.news, blocks: peerWire.blocks,
		vault: vault, client: client, tally: peerWire.tally, peerLifecycle: peerWire.lifecycle,
		rosterVault: peerWire.rosterVault,
		rwiBackfill: backfill,
	})
	assembledLifecycle = true
	return assembled, nil
}

func openNodeRWIBackfill(vault *vault.Vault, storage nodeStorage) (*rwibackfill.Backfill, error) {
	resumableDocuments, ok := storage.documentDirectory.(documentstore.ResumableStoredDocumentPageScanner)
	if !ok {
		return nil, fmt.Errorf("resumable stored-document scan is unavailable")
	}
	backfill, err := rwibackfill.Open(
		vault,
		resumableDocuments,
		storage.urlReceiver,
		storage.postingReceiver,
	)
	if err != nil {
		return nil, fmt.Errorf("open rwi backfill: %w", err)
	}
	return backfill, nil
}

// nodePeerClient picks the client for peer-protocol calls: a client tolerant
// of the self-signed certificates YaCy peers serve when https preference is
// on, and the plain egress client verbatim otherwise.
func nodePeerClient(config nodeConfig, client *http.Client) *http.Client {
	if config.PeerHTTPSPreferred {
		return newRuntimePeerProtocolClient(config)
	}

	return client
}

type assembleSurfacesInput struct {
	ctx                          context.Context
	config                       nodeConfig
	vault                        *vault.Vault
	client                       *http.Client
	peerClient                   *http.Client
	storage                      nodeStorage
	roster                       peerroster.Roster
	identity                     nodeidentity.Identity
	report                       nodestatus.Report
	tally                        *transfertally.Tally
	telemetry                    nodeTelemetry
	toggles                      *runtimeToggles
	hostLinks                    *hostlinks.SnapshotHolder
	remoteCrawl                  *remotecrawl.Broker
	peerLifecycle                *nodePeerLifecycle
	externalReachabilityEvidence *peerannouncement.ExternalReachabilityEvidence
}

type nodeSurfaces struct {
	crawl       crawlProcess
	dht         dhtOutboundProcess
	searcher    searchcore.Searcher
	suggest     searchcore.Searcher
	explanation searchcore.Searcher
	publicMux   http.Handler
	ranking     *rankingprofile.Holder
	hostRank    *hostrank.Holder
	spell       *spellcheck.Holder
	wordForms   *wordforms.Holder
	denylist    *urldenylist.Store
	judgments   *judgments.Store
	clicks      *clickcapture.Store
	models      *rankingmodel.Catalog
	safety      *safetymodel.Catalog
	trust       *hosttrust.Catalog
	activity    *searchactivity.Tracker
	theme       *portaltheme.Theme
	peerEvents  *peerReputationObserver
	corpusPass  *corpusSignalRefresh
}

func assembleNodeSurfaces(in assembleSurfacesInput) (nodeSurfaces, error) {
	runtime, err := buildRuntimeCrawlWithExchange(
		in.ctx,
		in.config.Crawl,
		in.identity,
		in.storage,
		in.vault,
		crawlbroker.CrawlerDataExchangeConfig{
			Demand:       crawlerSearchDemandReader{store: in.storage.searchDemand},
			AuthorizeKey: in.telemetry.crawlKeyAuthorizer,
		},
	)
	if err != nil {
		return nodeSurfaces{}, err
	}
	closeRuntime := true
	defer func() {
		if closeRuntime && runtime != nil {
			runtime.Close()
		}
	}()
	attachCrawlMetrics(runtime, in.telemetry.crawl)
	attachSearchIndexWriteMetrics(runtime, in.telemetry.indexWrites)
	attachIngestStageMetrics(runtime, in.telemetry.ingestStages)
	attachCrawlRunObserver(runtime, in.telemetry.crawlRuns, in.telemetry.recorder)
	ranking, denylist, err := openSurfaceStores(in.ctx, in.vault)
	if err != nil {
		return nodeSurfaces{}, err
	}
	attachCrawlURLDenylist(runtime, denylist)
	learning, err := openSearchLearningStores(in.ctx, in.vault, in.telemetry.storagePressure)
	if err != nil {
		return nodeSurfaces{}, err
	}
	attachContentSafetyClassifier(runtime, learning.safety)
	theme, err := portaltheme.Open(in.vault, themeEventSink(in.telemetry.recorder))
	if err != nil {
		learning.peerEvents.Close()
		return nodeSurfaces{}, fmt.Errorf("open portal theme: %w", err)
	}
	publicMux := http.NewServeMux()
	searchLimiter := publicratelimit.NewLimiter(
		searchRateTiers(in.config.SearchRate),
		httpguard.NewClientAddressResolver(in.config.TrustedProxies),
	)
	activityTracker := searchactivity.New(searchactivity.Mode(in.config.QueryLogMode))
	corpusSignals := newCorpusSignalSet(in, learning)
	searcher, suggest, explanation := mountSurfacePublicSearch(surfacePublicSearchInput{
		mux: publicMux, assembly: in, ranking: ranking,
		denylist: denylist, activity: activityTracker, signals: corpusSignals,
		theme: theme, learning: learning,
		admission: newTavilySearchAdmission(searchLimiter),
	})
	dht := buildSurfaceDHT(in, runtime)
	searchAccess := searchAccessPolicy(publicSearchAssembly{
		searchAuthorizer: in.telemetry.searchAuthorizer,
		searchAPIKey:     legacySearchAPIKeyFor(in.config),
	})
	limitedPublic := publicratelimit.Wrap(publicMux, searchLimiter, searchAccess.AuthenticatedRead)
	closeRuntime = false
	return nodeSurfaces{
		crawl:       runtime,
		dht:         dht,
		searcher:    searcher,
		suggest:     suggest,
		explanation: explanation,
		publicMux:   limitedPublic,
		theme:       theme,
		ranking:     ranking,
		hostRank:    corpusSignals.authority,
		spell:       corpusSignals.spelling,
		wordForms:   corpusSignals.wordForms,
		denylist:    denylist,
		activity:    activityTracker,
		judgments:   learning.judgments,
		clicks:      learning.clicks,
		models:      learning.models,
		safety:      learning.safety,
		trust:       learning.trust,
		peerEvents:  learning.peerEvents,
		corpusPass:  corpusSignals.refresh,
	}, nil
}

type publicSearchParts struct {
	searchDemand *searchdemand.Store
	ranking      *rankingprofile.Holder
	denylist     *urldenylist.Store
	activity     *searchactivity.Tracker
	hostRank     *hostrank.Holder
	spell        *spellcheck.Holder
	words        *wordforms.Holder
	theme        *portaltheme.Theme
	clicks       *clickcapture.Store
	models       *rankingmodel.Catalog
	reputation   *peerReputationObserver
	peerEvents   *peerReputationObserver
	admission    tavilyapi.SearchAdmission
}

func newPublicSearchAssembly(
	in assembleSurfacesInput,
	parts publicSearchParts,
) publicSearchAssembly {
	return publicSearchAssembly{
		storage:                in.storage,
		hostRank:               parts.hostRank.Current,
		spellCorrector:         parts.spell.Current,
		wordForms:              parts.words.Current,
		roster:                 in.roster,
		identity:               in.identity,
		dht:                    in.config.DHT,
		client:                 in.client,
		peerClient:             in.peerClient,
		peerHTTPSPreferred:     in.config.PeerHTTPSPreferred,
		searchAPIKey:           legacySearchAPIKeyFor(in.config),
		searchAuthorizer:       in.telemetry.searchAuthorizer,
		searchAdmission:        parts.admission,
		extractFetcher:         buildExtractFetcher(in.config, in.client),
		webFallback:            in.config.WebFallback,
		searchDemand:           parts.searchDemand,
		toggles:                in.toggles,
		queryLogMode:           in.config.QueryLogMode,
		activity:               parts.activity,
		searchMetrics:          in.telemetry.search,
		rankingWeights:         parts.ranking.Current,
		denylist:               parts.denylist,
		snippetEnricher:        buildSnippetEnricher(in.config, in.client),
		remoteTimeouts:         configRemoteTimeouts(in.config),
		indexRemoteResults:     in.config.IndexRemoteResults,
		storageGrowth:          in.telemetry.storagePressure,
		swarmMorphology:        in.config.SwarmMorphology,
		linksNewTab:            in.config.SearchLinksNewTab,
		clickCapture:           in.config.SearchClickCapture,
		clickRecorder:          newClickCaptureAdapter(parts.clicks, parts.models.Ranker(), parts.searchDemand),
		portalClickRecorder:    newPortalClickCaptureAdapter(parts.clicks, parts.models.Ranker()),
		learnedRanker:          parts.models.Ranker(),
		peerReputation:         parts.reputation,
		peerObservations:       parts.peerEvents,
		peerReachability:       in.peerLifecycle,
		peerNetworkGroup:       peerReputationNetworkGroup,
		selfSeed:               in.report.SelfSeed,
		observeRemoteResources: remoteSearchResourceTally(in.tally),
		theme:                  parts.theme,
	}
}

type nodeParts struct {
	mux           *http.ServeMux
	publicMux     http.Handler
	storage       nodeStorage
	announcer     peerannouncement.Announcer
	lanBeacon     *landiscovery.Beacon
	crawl         crawlProcess
	dht           dhtOutboundProcess
	report        nodestatus.Report
	searcher      searchcore.Searcher
	suggest       searchcore.Searcher
	explanation   searchcore.Searcher
	roster        peerroster.Roster
	rosterVault   peerRosterStorage
	news          *peernews.Pool
	vault         *vault.Vault
	client        *http.Client
	peerBlock     *peerblock.Store
	denylist      *urldenylist.Store
	activity      *searchactivity.Tracker
	identity      nodeidentity.Identity
	ranking       *rankingprofile.Holder
	hostRank      *hostrank.Holder
	hostTrust     *hosttrust.Catalog
	spell         *spellcheck.Holder
	wordForms     *wordforms.Holder
	judgments     *judgments.Store
	clicks        *clickcapture.Store
	models        *rankingmodel.Catalog
	safety        *safetymodel.Catalog
	swarmMorph    bool
	theme         *portaltheme.Theme
	peerEvents    *peerReputationObserver
	peerLifecycle *nodePeerLifecycle
	corpusPass    *corpusSignalRefresh
	rwiBackfill   *rwibackfill.Backfill
	tally         *transfertally.Tally
	events        *events.Recorder
	peerType      localPeerClassification
}

func newAssembledNode(parts nodeParts, toggles *runtimeToggles) node {
	rankingRuntime := newNodeRankingRuntime(parts)
	return node{
		peerMux:    parts.mux,
		publicMux:  parts.publicMux,
		readiness:  newReadinessEndpoint(parts.storage.searchIndex),
		indexStats: newIndexStatsEndpoint(parts.storage.searchIndex),
		searchExplain: newSearchExplainEndpoint(
			parts.storage.searchIndex,
			parts.ranking.Current,
			parts.hostRank.Current,
			parts.models.Ranker(),
			parts.denylist,
		).withGlobal(parts.explanation).withEvents(parts.events),
		searchRanking:  newSearchRankingEndpoint(parts.ranking),
		searchTune:     newSearchRankingTuneEndpoint(rankingRuntime.tuner),
		searchModel:    newSearchRankingModelEndpoint(parts.models),
		searchTrain:    newSearchRankingTrainEndpoint(rankingRuntime.trainer),
		searchRollback: newSearchRankingRollbackEndpoint(parts.models),
		safetyModel:    newSearchSafetyModelEndpoint(parts.safety),
		safetyTrain:    newSearchSafetyTrainEndpoint(parts.safety),
		safetyRollback: newSearchSafetyRollbackEndpoint(parts.safety),
		judgmentsAPI:   newSearchJudgmentsEndpoint(parts.judgments),
		hostTrustAPI:   newSearchHostTrustEndpoint(parts.hostTrust),
		rankingConsole: newRankingConsole(
			parts.ranking,
			rankingRuntime.tuner,
			parts.judgments,
			rankingConsoleLearning{
				trainer: rankingRuntime.trainer, models: parts.models, trust: parts.hostTrust,
			},
		),
		report:        parts.report,
		searcher:      parts.searcher,
		suggest:       parts.suggest,
		index:         parts.storage.searchIndex,
		docScan:       parts.storage.storedDocuments(),
		redirectPurge: newNodeRedirectPurge(parts.storage, parts.vault),
		anchorRefresh: inboundAnchorRefresher(parts.storage),
		activity:      parts.activity,
		searchDemand:  parts.storage.searchDemand,
		hostRank:      parts.hostRank,
		hostTrust:     parts.hostTrust,
		spell:         parts.spell,
		wordForms:     parts.wordForms,
		swarmMorph:    parts.swarmMorph,
		corpusPass:    parts.corpusPass,
		indexAdmin:    newIndexAdminController(parts.storage, parts.vault),
		postings:      parts.storage.postings,
		urlDirectory:  parts.storage.urlDirectory,
		roster:        parts.roster,
		rosterVault:   parts.rosterVault,
		news:          parts.news,
		sweeper:       newStorageSweeper(parts.vault, parts.storage),
		announcer:     parts.announcer,
		lanBeacon:     parts.lanBeacon,
		crawl:         parts.crawl,
		dht:           parts.dht,
		vault:         parts.vault,
		toggles:       toggles,
		client:        parts.client,
		peerBlock:     parts.peerBlock,
		denylist:      parts.denylist,
		clicks:        parts.clicks,
		identity:      parts.identity,
		theme:         parts.theme,
		peerEvents:    parts.peerEvents,
		peerLifecycle: parts.peerLifecycle,
		transferTally: parts.tally,
		peerType:      parts.peerType,
		rwiBackfill:   parts.rwiBackfill,
	}
}

func newRuntimeWireGate(
	config nodeConfig,
	report nodestatus.Report,
) httpguard.WireGate {
	return httpguard.WireGate{
		Guard: httpguard.NewRequestGuard(
			httpguard.DefaultMaxBodyBytes,
			httpguard.DefaultRequestTimeout,
		),
		Respond: httpguard.NewWireResponder(report),
		Address: httpguard.NewClientAddressResolver(config.TrustedProxies),
		Intake:  httpguard.NewIntakeGate(maximumConcurrentWireRequests),
	}
}

// mountNodeWireHandlers registers the YaCy wire-protocol routes and the
// crawl-compatibility routes on the peer router in one step. acceptRemoteIndex
// mirrors the advertised capability into the DHT-in transfer endpoints.
func mountNodeWireHandlers(
	in nodeWireHandlerAssembly,
) {
	mountNodeProtocol(nodeProtocolAssembly{
		router: in.router, identity: in.identity, storage: in.storage,
		peers: in.peers, potentialPeers: in.peerLifecycle, saturation: in.saturation,
		acceptRemoteIndex: in.config.AdvertiseRemoteIndex,
	})
	mountNodeCrawlCompatibility(in.router, in.identity, in.storage, in.remoteCrawl)
}

func mountNodeCrawlCompatibility(
	router httpguard.WireRouter,
	identity nodeidentity.Identity,
	storage nodeStorage,
	remoteCrawl *remotecrawl.Broker,
) {
	if remoteCrawl == nil {
		crawling.MountCrawlReceipt(router, identity)
		crawlurls.Mount(router, identity, storage.urlDirectory, crawlurls.DisabledRemoteCrawlURLs{})

		return
	}
	crawling.MountCrawlReceipt(router, identity, remoteCrawl)
	crawlurls.Mount(router, identity, storage.urlDirectory, remoteCrawl)
}

type nodeProtocolAssembly struct {
	router            httpguard.WireRouter
	identity          nodeidentity.Identity
	storage           nodeStorage
	peers             peerroster.Roster
	potentialPeers    documentsearch.PotentialPeerObserver
	saturation        *metrics.SaturationMetrics
	acceptRemoteIndex bool
}

func mountNodeProtocol(in nodeProtocolAssembly) {
	// One admission gate covers both DHT-in transfer endpoints (YaCy 1.6
	// load-limits the whole DHT intake), a separate one bounds concurrent
	// inbound remote searches (YaCy 1.0 distributed-search DoS protection).
	// Each shed request counts as a saturation event (USE method, OPS-07).
	transferGate := httpguard.NewObservedIntakeGate(
		dhtInboundTransferSlots,
		in.saturation.RejectionObserver(metrics.GateDHTTransfer),
	)
	urlmeta.MountTransferURL(urlmeta.TransferURLRoute{
		Router:   in.router,
		Identity: in.identity,
		Receiver: in.storage.urlReceiver,
		Senders:  in.peers,
		Gate:     transferGate,
		Accept:   in.acceptRemoteIndex,
	})
	rwi.MountTransferRWI(rwi.TransferRWIRoute{
		Router:   in.router,
		Identity: in.identity,
		Receiver: in.storage.postingReceiver,
		Senders:  in.peers,
		Gate:     transferGate,
		Config: rwi.Config{
			BatchCap:          receiveBatchCap,
			PauseMilliseconds: receiveBusyPauseMilliseconds,
			AcceptRemoteIndex: in.acceptRemoteIndex,
		},
	})
	nodestatus.MountQuery(
		in.router,
		in.identity,
		in.storage.postings,
	)
	documentsearch.MountSearch(in.router, in.identity, documentsearch.SearchConfig{
		Index:          in.storage.postings,
		Documents:      in.storage.urlDirectory,
		DocumentStore:  in.storage.documentDirectory,
		AnalyzerSearch: searchlocal.NewSearcher(in.storage.searchIndex),
		Evidence:       searchIndexQueryMatchEvidenceAnalyzer{},
		MatchesPerTerm: searchPostingsPerWord,
		Gate: httpguard.NewObservedIntakeGate(
			inboundRemoteSearchSlots,
			in.saturation.RejectionObserver(metrics.GateRemoteSearch),
		),
		PotentialPeers: in.potentialPeers,
	})
}

func newStorageSweeper(vault *vault.Vault, storage nodeStorage) eviction.Sweeper {
	return eviction.NewSweeper(
		vault,
		storage.postingPurger,
		storage.references,
		storage.urlEvictor,
		storage.documentEvictor(),
		storage.urlDirectory,
		storage.staleness,
		eviction.Config{
			TargetFraction: evictionTargetFraction,
			BatchSize:      evictionBatch,
			PostingOnly: eviction.NewPostingOnlyURLSource(
				storage.postingPages,
				storage.urlDirectory,
			),
		},
	)
}

// openNodeCore resolves the node identity and opens the storage stack — the
// first, order-sensitive steps of assembly.
func openNodeCore(
	ctx context.Context,
	config nodeConfig,
	vault *vault.Vault,
	admissions ...growthAdmission,
) (nodeidentity.Identity, nodeStorage, error) {
	identity, err := nodeIdentityWithBirthDate(ctx, config, vault)
	if err != nil {
		return nodeidentity.Identity{}, nodeStorage{}, err
	}
	storage, err := openRuntimeNodeStorage(ctx, vault, config.SearchIndexPath, admissions...)
	if err != nil {
		return nodeidentity.Identity{}, nodeStorage{}, err
	}

	return identity, storage, nil
}

// openSurfaceStores opens the vault-backed stores the public surfaces and
// the crawl scheduler need.
func openSurfaceStores(
	ctx context.Context,
	vaultStore *vault.Vault,
) (*rankingprofile.Holder, *urldenylist.Store, error) {
	ranking, err := rankingprofile.Open(ctx, vaultStore)
	if err != nil {
		return nil, nil, fmt.Errorf("open ranking profile: %w", err)
	}
	denylist, err := urldenylist.Open(vaultStore, time.Now)
	if err != nil {
		return nil, nil, fmt.Errorf("open url denylist: %w", err)
	}
	return ranking, denylist, nil
}

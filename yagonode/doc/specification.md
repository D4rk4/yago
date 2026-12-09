# YaCy-Compatible Go Peer — Technical Specification

## Context

The project implements YaCy-compatible node behavior in Go in small
compatibility-preserving slices. The target is a practical self-hosted
YaCy-compatible search peer that can join the YaCy peer-to-peer network,
exchange RWI and URL metadata, crawl configured sites, serve local and federated
full-text search, expose a Tavily-compatible Search API, and provide
operational and administrative surfaces.

The original lightweight RWI node remains the baseline implementation, not the
final product boundary. Compatibility means preserving YaCy wire protocol
shapes and observable peer behavior where Go code implements the same feature.
Go internals do not need to copy Java source code, Java storage engines, Solr,
Lucene, or Kelondro.

RWI is a compatibility and exchange layer, not the primary local search engine.
Local search uses the document store plus the full-text backend abstraction;
the embedded pure-Go Bleve implementation is the committed production backend.

Opening an existing Bleve index SHALL open its shard handles without synchronously
forcing segment consolidation or scanning every active segment into the operating
system page cache. Once the node has bound its listeners, it MAY consolidate
segments and warm read caches asynchronously. These tasks SHALL NOT block
readiness or ordinary searches. A cold search SHALL load the storage pages it
needs through normal index reads.

## Target Architecture

```text
yago-node
  - YaCy /yacy/* compatibility
  - peer roster, seedlists, liveness, DHT inbound/outbound
  - RWI vault + URL metadata vault
  - P2P policy, quotas, metrics
  - embedded Bleve full-text index behind SearchIndex
  - document store
  - snippets, phrase/proximity, filters, facets
  - Tavily-compatible /search, /extract, /crawl, and /map
  - YaCy-compatible public search adapters and portal
  - server-rendered Carbon-token admin console with htmx

yago-crawler
  - persistent crawl frontier
  - bounded asynchronous HTTP page workers with a five-second attempt deadline
  - optional browser slow fetch path
  - robots.txt, sitemap, canonicalization, politeness
  - content extraction and deduplication
  - emits DocumentIngest + RWI postings + URL metadata
```

`yago-crawler` owns URL discovery, its persistent frontier, retry and recrawl
selection, robots policy, host politeness, fetching, content extraction, and
removal decisions. `yago-node` serves search and stores search-demand signals;
it does not enqueue URLs, maintain a crawl frontier, or set recrawl times. Search
exposure and click records are keyed by topic and canonical URL, with aggregate
counts and latest activity times. Focused seeds use the same record shape and
receive a priority signal.

The crawler reads search demand through the authenticated
`CrawlerDataExchange.ReadSearchDemand` RPC. It applies a 30-day demand half-life
and chooses which URLs and domains to visit. It stores fetched document
mutations in its own durable outbox and asynchronously submits them through
`StreamDocumentMutations`. The node validates the crawler API key, applies
upserts and removals to the document, full-text, URL-metadata, and RWI stores,
then acknowledges each mutation. The node does not require a crawl-order lease
to accept those mutations.

The legacy `CrawlExchange` order and lease messages remain during transition for
older workers. The current `yago-crawler` does not consume that queue. New work
uses search-demand records and focused-seed signals; no node order producer is
part of the current crawler flow. Successful Admin crawl submissions record
each seed URL using the crawl name as the topic, or a fixed operator-focus topic
when no name is supplied. The crawler decides how those focused records affect
its frontier. A focused URL whose latest focus is newer than its last completion
is eligible for another attempt; a completion after that focus prevents a
redundant repeat. If restored node demand has a lower sequence than the
crawler's saved cursor, the worker restarts its incremental read. Ordinary
search demand continues to use the crawler's recrawl interval.

Search, document storage, peer protocol, crawler orchestration, and Admin UI
remain narrow internal components. A future process split requires its own ADR
and synchronized Docker, systemd, package, listener, and failure-semantics work;
it is not an assumed deployment dependency.

## Non-Goals

* Copying Java YaCy source code into this repository.
* Requiring Java, Solr, Lucene, Elasticsearch, Kelondro, or Java runtime
  services for core Go peer operation.
* Treating RWI as the only or primary local full-text search index.
* Turning the Tavily-compatible API into a proxy for a paid external search
  service; there is no outbound upstream Tavily integration.
* Copying servlet-style YaCy UI internals into the admin UI.
* Claiming unsupported YaCy endpoints as compatible; incomplete surfaces must be
  explicit in documentation and status output.
* Executing remote crawl work without an explicit safety policy.

## Functional Requirements

* The node SHALL advertise one YaCy Senior peer identity.
* The node SHALL persist an automatically generated YaCy peer hash and name when
  operators do not configure them, and SHALL allow operators to pin either value.
* The node SHALL allow operators to configure the public host and port advertised in its YaCy seed.
* The node SHALL allow operators to configure the public endpoint used for YaCy-compatible reachability self-tests.
* The node SHALL bind every configured peer, operations, and public-search HTTP
  listener before starting peer greeting or announcement loops. If any HTTP bind
  fails, it SHALL close the listeners already opened and SHALL NOT start those
  presence loops.
* The node SHALL announce itself through configured YaCy seedlists.
* One configured-seedlist refresh SHALL share one ten-second aggregate deadline,
  run at most eight source fetches concurrently, retain completed sources when
  another source reaches that deadline, and retain at most 4,096 unique seeds
  and 16 MiB across the complete refresh. It SHALL reject advertised future
  observations and observations older than 24 hours, retain the freshest
  duplicate hash, and return a deterministic freshness/hash order.
* The node SHALL serve YaCy seedlists with upstream-compatible request filters,
  including minimum peer version filtering.
* Seed-list request numbers SHALL follow Java's signed 32-bit integer and
  binary32 `Float.parseFloat` behavior. Malformed request numbers SHALL use the
  upstream defaults, and `node`, `me`, and `address` SHALL recognize only
  `true`, `on`, and `1` as true values.
* Plain seed-list rows SHALL use the shorter YaCy `b|` or `z|` compact seed
  representation. Address projection SHALL preserve the primary advertised
  host before unique alternatives. HTML seed-list routes SHALL retain the
  extension-derived `text/html` type, while JSONP SHALL retain `application/json`.
* The node SHALL parse YaCy seed wire forms from configured seedlists without discarding otherwise valid peers over documented or observed `UTC` field variants.
* The YaCy hello endpoint SHALL preserve `iam` as an opaque wire value for exact
  authentication. Its optional `count` SHALL use Java signed-decimal int32
  parsing with BMP `Character.digit(char, 10)` values and ASCII signs, reject
  supplementary digits, and fall back to zero when absent, malformed, or
  outside that range. Seed-list `maxcount` SHALL use the same integer parser and
  its upstream default after invalid input. The raw hello seed SHALL contain at
  most 16,000 Java `String.length()` UTF-16 units before generic seed decoding.
* Every authenticated YaCy request adapter SHALL preserve whether the remote
  network field was absent or explicitly empty. A missing field SHALL default
  to `freeworld`; a present empty field SHALL remain empty and fail
  authentication against `freeworld`; an empty local configuration SHALL still
  denote `freeworld`.
* The YaCy query endpoint SHALL treat `iam` and `youare` as opaque wire values,
  authenticate against the exact `iam`, and require an exact local-hash target.
  It SHALL return the stock constant `1` for `lurlcount`, the unresolved template
  marker for an authenticated unknown object or failed per-word RWI read, and
  the rejected response with an unresolved template time before authentication.
  Its HTML route SHALL retain the extension-derived `text/html` type without
  changing other key-value protocol routes.
* The node SHALL allow operators to configure a proxy for outbound connections.
* The node SHALL be reachable through one stable public endpoint.
* The node SHALL support peer discovery and peer liveness exchange.
* The node SHALL rotate its next peer news publication into the advertised seed news attribute once per announcement cycle and SHALL accept valid same-network news attachments from arriving peer seeds into its incoming news queue.
* A decoded peer-news record SHALL NOT exceed 1 KiB and SHALL carry an exact
  second-resolution creation time. Ordinary records SHALL expire after 24 hours;
  profile-update and crawl-start records SHALL expire after 72 hours. The durable
  queue SHALL retain at most 4,096 rows and 4 MiB, and duplicate history SHALL
  retain at most 4,096 identities. Retention SHALL keep the newest creation times
  under out-of-order intake, persist across restart, make cleanup progress in
  bounded commits, and SHALL NOT serve or publish corrupt, expired, orphaned, or
  category-mismatched rows. Only a stored-value error explicitly classified as
  corruption MAY authorize repair or removal. An operational inspection or read
  error SHALL be returned, SHALL NOT authorize repair of the unread value, and
  SHALL roll back the current atomic page; earlier committed pages SHALL remain
  durable and cleanup SHALL resume from its last durable cursor. Admission and
  rotation SHALL persist recovery evidence before cross-shard mutation and clear
  it only after replay or rollback and idempotent reconciliation complete.
* The YaCy peer-message endpoint SHALL bound the wire-decoded subject to 100
  bytes and body to 10,240 bytes. Its durable mailbox SHALL retain at most 1,024
  records and 8 MiB, evict oldest records deterministically, check stored encoded
  size before decoding legacy values, and commit bounded startup-cleanup progress.
  Ordinary writes SHALL maintain exact retained record and byte state without a
  full mailbox scan. Only a stored-value error explicitly classified as
  corruption MAY authorize repair or removal. An operational inspection or read
  error SHALL be returned, SHALL NOT authorize repair of the unread value, and
  SHALL roll back the current atomic page; earlier committed pages SHALL remain
  durable and cleanup SHALL resume from its last durable cursor. Admission SHALL
  persist recovery evidence before cross-shard mutation and clear it only after
  replay or rollback and idempotent reconciliation complete.
* The node SHALL report cumulative counts of words and URLs sent to and received from peers in its advertised seed statistics. Each resource in a successful outbound remote-search response SHALL increment both received totals once; a failed or empty response SHALL change neither total. Current values SHALL include unflushed observations. A periodic worker SHALL attempt persistence on a 30-second cadence. Each changed counter SHALL use an independent single-record transaction. A failed counter update SHALL retain that counter and every not-yet-attempted counter without replaying a committed counter. A graceful stop SHALL drain after HTTP and background transfer producers quiesce, using a fresh bounded context. Persisted totals SHALL survive restart. A process or host crash MAY lose every pending observation since the last successful counter flush, including observations retained across repeated storage failures.
* The node SHALL reject peer-liveness callers that present this node's immutable
  peer hash as their own identity. A distinct hash sharing the advertised
  endpoint SHALL remain a distinct peer.
* After network authentication, the node MAY retain an inbound peer-liveness
  caller only when its seed contains a usable advertised endpoint, or an
  advertised port can be combined with the trusted transport address. It SHALL
  replace the claimed peer type with the local callback result. A successful
  callback SHALL retain or promote that caller as `senior`; a failed callback
  SHALL retain or demote it as `junior` in the existing bounded persistent peer
  reservoir.
* The inbound peer-liveness callback SHALL use one aggregate 6.5-second HTTP
  budget or 13-second HTTPS-first budget and SHALL accept only a nonnegative
  RWI-count response. Its resulting caller observation SHALL use a separate
  bounded persistence context so request cancellation cannot erase a valid
  `junior` result. An unspecified advertised address SHALL use a usable trusted
  transport address or remain unobserved.
* A locally observed `junior` peer SHALL remain visible in the complete Admin
  roster but SHALL NOT enter reachable membership, peer-liveness seed replies,
  exported seed lists, search candidate selection, or DHT target selection.
  Locally observed `senior` peers MAY enter those surfaces under the existing
  active-set, freshness, capability, blocking, and routing gates.
* The node SHALL honor the requested peer count in peer-liveness requests and
  select the freshest eligible peers with a stable hash tie-break.
* The node SHALL receive inbound DHT RWI postings.
* Sharded vault collection writes SHALL check record presence and stored bytes with one lookup.
  An identical posting SHALL still update its URL reference projection when needed.
  Collection lengths, synchronous commit rules, and stored formats SHALL NOT change.
* Before an accepted RWI posting batch is written, the node SHALL warm its
  posting pages with up to eight background readers. This applies to crawl ingest
  and inbound DHT transfers. A failed warm-up SHALL NOT change the receipt or
  the write. Durability, visibility, and recovery SHALL NOT change.
* Inbound RWI and URL-metadata DHT transfers SHALL require the authenticated
  sender hash to resolve in the persistent peer roster before storage. A known
  inactive or junior sender SHALL remain eligible; an unknown sender SHALL be
  rejected.
* The node SHALL receive URL metadata associated with RWI postings.
* The node SHALL preserve YaCy network-unit authentication behavior for the
  default `freeworld` unit and peers configured with the same network name.
  The operator MAY select Java YaCy's `salted-magic-sim` calculation for a
  controlled private network only with a nonempty shared secret. In that mode,
  outbound peer requests SHALL carry a fresh bounded salt and matching digest,
  and inbound peer requests SHALL fail closed unless that digest validates for
  the authenticated caller identity.
* Each inbound RWI or URL-metadata transfer SHALL retain no more than 1,000
  rows. Saturated RWI admission SHALL return the parseable YaCy HTTP 200
  `too high load` response. An oversized RWI request or RWI storage,
  cancellation, or pre-commit deadline pressure SHALL return HTTP 200 `busy`
  whose `pause` is expressed in milliseconds. A declared URL count above 1,000
  SHALL fail before per-row allocation; after successful parsing, URL admission,
  storage, cancellation, or pre-commit deadline pressure SHALL return the
  endpoint's HTTP 200 not-granted response.
* Inbound DHT transfer metrics SHALL observe only YaCy wire endpoint traffic;
  local crawl and index writes SHALL NOT affect them. RWI-to-URL metric
  reconciliation SHALL use a process-local non-durable FIFO set of at most
  65,536 URL hashes. A newly stored identity SHALL increment the metric once,
  an already-existing identity SHALL release its pending observation without an
  increment, and a rejected identity SHALL remain pending for retry. Eviction or
  restart MAY omit a correlation increment but SHALL NOT affect accepted storage.
* The node SHALL distribute stored RWI postings and URL metadata to compatible peers when configured.
* The node SHALL track public reachability independently from outbound DHT
  distribution, matching YaCy's client-side sender behavior. At least one
  current `senior` or `principal` external hello classification SHALL report
  reachable; an all-`junior` current set SHALL report unreachable. Only when no
  current observer classification exists MAY an explicitly configured public
  YaCy-compatible RWI-capacity self-test provide the state. An automatically
  derived local or loopback query SHALL NOT establish public reachability.
  Unknown or unreachable inbound status SHALL NOT close outbound distribution.
* External hello classifications SHALL be process-local, keyed by observer peer,
  limited to 1,024 observers, and expired after 15 minutes. `senior` and
  `principal` SHALL confirm external reachability; `junior` SHALL invalidate only
  that observer's positive classification. Only an observer whose primary
  advertised address is a public IP literal SHALL contribute evidence. A greet
  transport failure SHALL contribute no classification.
* The persistent peer roster SHALL exclude the immutable local peer hash from
  every admission, lookup, candidate, count, and Admin projection. A successful
  direct hello SHALL refresh the responder's advertised metadata while retaining
  the endpoint that was actually contacted; indirect gossip SHALL NOT overwrite
  that direct observation.
* The persistent peer roster SHALL live in its own bbolt file,
  `${YAGO_DATA_DIR}/peerroster.db`, separate from the main sharded vault, so
  roster writes never wait behind document ingest. On the first start with
  that file, the node SHALL copy, verify, and mark complete the roster rows
  held in the main vault before serving; later starts SHALL NOT copy again.
  A failed copy SHALL stop startup and leave the main-vault rows untouched.
* The persistent peer roster SHALL serialize membership mutations through a
  cancellation-aware permit. A transport failure SHALL move a retained peer out
  of reachable membership for a ten-minute retry interval without deleting it;
  successful contact SHALL promote it again, and retained observations SHALL
  expire after 24 hours. A successful response in one search session SHALL take
  precedence over another transport failure for the same peer. Invalid protocol
  data SHALL affect reputation without changing transport reachability.
* A repeated caller observation SHALL refresh reachable membership in memory
  without a roster write when the stored row has the same verification level,
  no retry cooldown, the same answered endpoint, and the same seed apart from
  its statistics, and was written less than five minutes earlier. An unverified
  caller observation SHALL NOT write a peer that is already known.
* A persisted peer's primary row SHALL retain the v0.0.20 timestamp-plus-seed
  encoding. Retry, expiry, and verification evidence SHALL use additive internal
  metadata bound to that complete row and to its own lifecycle fields. Missing,
  malformed, corrupted, orphaned, or stale metadata SHALL fall back to
  conservative legacy lifecycle state. Startup SHALL inspect at most 4,096
  metadata rows and persist its cleanup cursor so repeated starts eventually
  cover the complete keyspace without an unbounded scan.
* Exact normalized advertised host and port pairs SHALL have one routable owner.
  A verified observation SHALL displace an unverified claimant without treating
  endpoint equality as peer identity. Startup SHALL reduce a legacy oversized
  roster to its bounded verification-prioritized fresh working set in one value
  scan followed by bounded key-only deletion pages, evict expired rows first,
  and rebuild endpoint ownership from the retained set before serving directory
  lookups.
* Peer protocol transport SHALL derive at most five unique advertised hosts in
  deterministic order: the seed's primary `IP` host followed by `IP6` entries in
  their wire order. IPv6 literals SHALL use bracketed URI authorities, and a seed
  with only `IP6` SHALL remain addressable. Hello and callback attempts SHALL
  first try the endpoint at which the peer last answered with its own identity,
  while the peer still advertises it, and SHALL share one operation deadline
  rather than multiplying it per host. A successful
  alternate host SHALL become the stored primary host only after peer-hash
  verification; DNS aliases SHALL NOT merge peer identities. Outbound RWI and
  URL metadata transfers SHALL divide the earlier caller or HTTP-client
  deadline across those candidates rather than restarting it for each address.
* The node SHALL choose outbound DHT transfer targets using YaCy DHT ring ordering and advertised remote-index capability.
* The node SHALL recover outbound RWI postings selected for DHT handoff after restart when they have not been confirmed as accepted by every queued redundancy target. A successful copy SHALL NOT clear the recovery record while another in-memory copy remains.
* The outbound DHT feed SHALL select fresh RWI postings when every queued chunk belongs to a peer in retry delay or quarantine. A queued chunk of a ready peer SHALL stop the feed. The fresh selection SHALL NOT exceed the free space of the fullest delayed chunk, so no chunk grows past 1000 RWI rows. A failed feed SHALL return each delayed chunk to its length before the feed, remove the chunks that the feed created, and restore only the fresh selection.
* Outbound RWI selection SHALL commit its complete recovery journal before a separate update removes live postings. Restoration SHALL commit live postings before a separate update releases their recovery entries. A failed cross-shard phase MAY retain duplicate live and recovery rows, but after reopen every affected posting SHALL remain present in at least one location and recovery SHALL converge idempotently. A restore never replaces a posting written after selection, and selection never removes a posting that changed after it was chosen.
* A restore or confirmation SHALL act only on a recovery entry that still holds the posting its own batch selected. An entry replaced by a later selection of the same posting SHALL remain in place, and the earlier batch SHALL neither restore nor release it. Restart recovery SHALL restore every remaining recovery entry whose live posting is absent and release it.
* A posting purge of a posting that is still live, including URL deletion, SHALL drop the matching postings that are waiting for DHT transfer in the same transaction, so a later restore or restart recovery SHALL NOT bring them back. A posting already sent to a peer SHALL NOT be recalled.
* An `ok` transfer response carrying `errorURL` SHALL be applied per URL hash. Before a reported posting is restored, every queued redundancy sibling for that posting SHALL be cancelled. Postings for reported hashes SHALL remain recoverable for retargeting, while unaffected postings MAY complete after their final queued redundancy copy succeeds. A failed local restore SHALL remain local-only and SHALL be retried before another network handoff.
* After the final accepted redundancy copy, a failed local recovery-journal confirmation SHALL retain the complete confirmation batch for a local-only retry before another network handoff. The retry SHALL NOT resend the accepted postings or contribute peer-failure evidence, and the batch SHALL clear only after the complete local confirmation transaction succeeds.
* A selected posting whose local URL metadata is known missing SHALL be finalized without transfer so its recovery record cannot survive indefinitely. A metadata-backed posting with no eligible target SHALL be restored to the local RWI index.
* A non-`ok` DHT transfer response SHALL restore the selected postings for retargeting and clear the failed endpoint's advertised remote-index capability only while its persisted address still matches the attempted seed. A response pause SHALL be a minimum endpoint cooldown. Transport failures MAY retry the same endpoint only for a bounded number of attempts before restoring the postings for retargeting.
* The node SHALL serve remote RWI search requests with receiver-side ceilings of
  10 results and 3,000 milliseconds. When that endpoint-owned deadline expires,
  it SHALL return HTTP 200 with a measured `searchtime`, an empty result set, and
  no partial `indexcount` or `indexabstract`; caller-owned cancellation and
  deadlines SHALL remain errors.
* A remote RWI search request SHALL retain at most 32 required hashes, 32
  excluded hashes, 32 requested abstract hashes, and 128 URL hashes. Every
  returned resource copy SHALL carry an enhanced-base64 `wi` containing the
  complete fixed-order 20-column YaCy `WordReferenceRow` property form. The
  node SHALL NOT persist that response-only field into URL metadata.
* A remote RWI search SHALL apply a requested author as case-insensitive stored
  metadata containment and SHALL apply requested URL-regex, file-extension, and
  protocol constraints from the decoded URL before top-k selection. The joined
  candidate set SHALL remain bounded by the existing per-term posting cap. A URL
  pattern SHALL contain at most 2,048 bytes and SHALL use Go RE2 full-match
  semantics; URL and author metadata decoding SHALL remain independently
  bounded. `prefer`, `profile`, `collection`, and `timezoneOffset` MAY remain
  accepted without changing RWI ranking when no trustworthy local signal exists.
* Every outbound remote search that has a current self seed SHALL send the same
  hash in `iam` and the compact seed in `myseed`, including on an open network,
  and SHALL carry every directly representable language, site-host, author,
  file-type, URL-filter, and preference value. An authenticated inbound search
  MAY retain a valid `myseed` only as one bounded potential peer when its hash
  equals `iam`. Such an observation SHALL replace every advertised host with the
  trusted transport IP, retain only the peer hash and port, force the local type
  to `virgin`, never overwrite a known peer, and never enter reachable membership.
  A later ordinary hello SHALL remain responsible for verification and promotion.
* An outbound remote search SHALL reject a peer response before resource
  observation or result conversion when any resource lacks `wi`, its decoded
  value is not the complete fixed-order 20-column YaCy `WordReferenceRow`, or
  the attached URL hash differs from the resource URL hash. Rejected resources
  SHALL NOT reach ranking, cache, or crawl sinks, and the peer SHALL receive an
  invalid-result reputation observation.
* One outbound remote query SHALL start at most 32 physical peer HTTP attempts,
  independently of logical peer-call and morphology budgets. Alternate addresses
  SHALL divide the remaining peer deadline. A response-body I/O failure after
  headers SHALL be a transport failure eligible for the next advertised address;
  oversized, malformed, or WordReference-invalid responses SHALL NOT be retried
  as transport failures. Resource, index-abstract, and secondary response
  outcomes SHALL feed the same request-scoped peer lifecycle reduction.
* Validated remote-search metadata MAY enter the operator-controlled asynchronous
  document and full-text cache without overwriting locally crawled content. A
  peer-attached response RWI SHALL NOT be copied into the local exchange vault
  without durable provenance and expiry. Peer `references` SHALL NOT alter
  ranking or query expansion; locally generated response topics MAY remain.
* The node SHALL serve local search requests through YaCy-compatible search surfaces.
* A failed relaxed local search SHALL preserve already validated strict results
  and report incomplete coverage. A completed ranked page SHALL remain available
  alongside a deadline error, without being cached as a complete search. Ready
  session pages SHALL NOT wait for another page's extension; an extension waiter
  SHALL stop when its request is canceled. An empty complete lexical candidate
  set SHALL skip scored analyzer retrieval. For an eligible conditional web
  request with sufficient remaining time, execution-slot waiting SHALL reduce
  the primary stage budget while reserving one second for web retrieval and
  100 milliseconds for response assembly. Local recovery MAY overlap web work. First-seen-bounded
  requests SHALL NOT reserve time for an ineligible external provider.
* A standalone identifier can have two mixed alphanumeric parts with a dash between them. Local search requires both parts and the dash in one indexed field value. Letter case and the Unicode dash variant can differ.
* An unscored fuzzy candidate branch stops when a required term has no possible match on that shard. Other analyzer branches remain eligible.
* An empty verified web result set does not require a duplicate check against primary results.
  The next eligible engine can start while primary search continues.
* The node SHALL expose YaCy-compatible public search JSON, RSS, HTML, OpenSearch description, and suggestion subsets backed by local full-text search and DHT-selected reachable-peer search where applicable.
* A local full-text `site:` constraint SHALL admit only the exact normalized host and its counterpart with one leading `www.` label. No other host, including arbitrary subdomains and suffix-confusion hosts, SHALL be admitted. A request containing only operators SHALL remain keyword-seeded and SHALL NOT trigger a full-corpus match-all scan.
* The node SHALL support federated search across local and DHT-selected reachable peer results. Remote targets SHALL pass advertised RWI-inventory gates, balance redundant candidates randomly within each vertical partition, and retain partition coverage before redundancy. With the default exponent 4 and an eligible candidate in every partition, a one-word request SHALL query all 16 vertical partitions within the fixed 32-attempt budget. Global peer-query hashing SHALL preserve every nonblank parsed term because the wire boundary has no reliable document language for language-specific function-word decisions. Every multiword primary request SHALL carry stock YaCy `abstracts=auto`, and exact secondary recovery SHALL consume only the index abstracts returned by those primary requests without separate per-term abstract probes. When swarm morphology is enabled, a multiword query SHALL retain one exact conjunctive primary request. Its bounded abstract recovery MAY address corpus-observed forms and regular forms verified by supported Snowball-rule analyzers, SHALL union forms within each original query requirement, SHALL intersect across every original requirement, and SHALL use the original query for evidence and ranking. It SHALL retain at most 12 forms per requirement, 20 forms across the request, and two peers per form. Candidate generation SHALL NOT claim to identify a single query language. It SHALL retain every applicable rule-backed analyzer identity even when its stem is unchanged or equal to another analyzer's stem, SHALL round-robin proposals across those identities under a 2,048-attempt cap, and SHALL retain a proposal only when its proposing analyzer maps it back to that analyzer's query stem. Duplicate surfaces SHALL collect their distinct verifying analyzer identities. One global order SHALL prefer distinct-analyzer agreement, shorter edit distance and length difference, greater retained prefix and rule support, analyzer priority, and lexical order; the original form SHALL remain first and the result SHALL contain no more than 12 surfaces in total. Rule-based generation SHALL accept only terms from four through 32 Unicode runes and SHALL return only the normalized base form outside that range. After intersection, each peer SHALL receive at most one stock-compatible secondary metadata request. That request SHALL carry the union of term hashes and selected URL hashes that the peer proved through its own abstracts, matching Java YaCy's `SecondarySearchSuperviser` rather than a Yago-only extension. Primary, abstract, and metadata work SHALL share the existing aggregate remote deadline, actual-attempt ceiling, and response, metadata-row, and abstract-entry budgets. A resource-producing request to a cooperating Yago peer MAY additionally use its negotiated wire requirements, whose hash multiset SHALL match that exact primary wire request, for one strict analyzer-backed candidate search inside the same peer request. A requester MAY map a validated single-word variant ordinal back to its original ranking requirement only through its own one-to-one morphology plan; a peer SHALL NOT supply remapping data. That search SHALL retain at most 32 candidates, SHALL stop after 100 milliseconds, SHALL preserve every wire requirement, and SHALL NOT add a variant request or network round. Stock YaCy peers SHALL retain exact RWI behavior. The rule-derived supplement can address common regular siblings absent from the requester's corpus, but a suppletive or analyzer-unconnected form remains undiscoverable unless it was observed or a cooperating peer supplies analyzer recall.
* Exact local retrieval SHALL build a required-term conjunction for each candidate language analyzer and exempt a word only inside a branch whose analyzer folds it away; every analyzer-position component group of one source term SHALL remain required. Latin-script queries SHALL reach every registered Latin-language analyzer. Ambiguous function words SHALL be verified against the stored document analyzer before admission. Chinese, Japanese, and Korean branches SHALL index mandatory source-offset-preserving character unigrams and overlapping bigrams, so a one-character query and a shorter sequence inside a longer unsegmented run remain searchable. Chinese and Japanese document analyzers MAY add optional dictionary segments as ranking evidence, and Chinese indexing/querying MAY canonicalize only mappings that preserve the original code-point count and byte-span correspondence. Query recall SHALL NOT depend on optional dictionary segments. Pseudo-relevance terms SHALL only reorder exact matches. Fuzzy recovery SHALL run only after a true miss, use the same analyzer-specific conjunction rule, require every retained parsed term through bounded analyzer-consistent edit distance with a shared-prefix floor, disable fuzzy matching for tokens above 64 Unicode runes, and SHALL NOT use document-wide character-gram conjunctions. Distance-two recovery SHALL preserve the first four Unicode runes. Every disk query SHALL inspect its request context immediately before and immediately after term-reader construction, `Next`, `Advance`, and supported Scorch optimization boundaries; SHALL perform no later term-reader operation after cancellation; SHALL close a reader returned after cancellation; and SHALL preserve query validation, honest exhaustion, failures, and supported term-reader optimization. Disk fuzzy query construction SHALL additionally inspect its request context immediately before and immediately after every field-dictionary step, SHALL enumerate no later entry after cancellation, and SHALL preserve every fuzzy-automaton and BM25 reader capability the underlying reader provides without inventing an unsupported capability. In-memory queries SHALL remain unchanged. Local snippets SHALL use a bounded stored-document evidence scan over matched literal, morphological, or bounded fuzzy surfaces and, when the evidence carries term positions, SHALL show the window of at most 320 runes inside one field value that covers the most distinct query requirements, preferring the shorter span and then the earlier offset; a heading-only or trusted-anchor-only match SHALL render evidence from that field. The excerpt SHALL then start and end at a sentence or paragraph boundary, a Unicode sentence terminal followed by whitespace or a line break, without cutting the selected matches, and SHALL keep the bounded window when no such boundary exists. Human search surfaces SHALL mark validated query-match offsets obtained by applying that result's indexed language analyzer to its bounded final snippet. A hydrated local result SHALL retain at most 128 absolute stored-body query spans from the same evidence pass. A local result with body evidence SHALL link the public cached-copy surface to `GET /cached` with exactly one `u`, `analyzer`, `start`, and `end` value and one to 32 repeated `terms` values. The analyzer SHALL contain at most 64 lowercase ASCII letters, digits, underscores, or hyphens; each term SHALL contain at most 256 UTF-8 bytes and all terms at most 4 KiB; `start` and `end` SHALL be decimal byte-offset anchors with `0 <= start < end <= 2^30` and an at-most-8-KiB requested range. The stored anchor SHALL exist and preserve UTF-8 boundaries. The cached passage SHALL expand it by at most 256 source runes on each available side without crossing the 2,048-rune result cap, then return at most 128 analyzer spans relative to the expanded passage. Invalid passage parameters, analyzer identities, or stored ranges SHALL return HTTP 400; an absent passage source or document SHALL return HTTP 404; a backend failure SHALL return HTTP 500. A request carrying only `u` SHALL retain the ordinary full cached-copy behavior. Before lexical ranking, up to the first 500 peer, web, and legacy-RWI candidates without authoritative evidence SHALL analyze only their bounded visible title, snippet, and decoded URL in memory while the request context remains live. A compatible row language hint SHALL select its registered analyzer; a conflicting, absent, or unregistered hint SHALL use script routing, and a script without a registered candidate SHALL use the Unicode-normalizing standard analyzer. Position keys SHALL preserve at most 32 raw query requirements, each field SHALL retain at most 64 positions per requirement, and the snippet SHALL retain at most 128 validated byte spans. Analyzer evidence is authoritative even when it contains no span. Invalid or empty visible text, unavailable analyzer infrastructure, and rows not completed before cancellation or deadline SHALL retain bounded Unicode word-form matching, boundary-aware literal identifiers, and intra-token matching for scripts that do not conventionally delimit every word with whitespace.
* Ordinary requested-hit retrieval over an analyzer-scoped disk index SHALL execute one native Bleve alias query. Within every child `IndexReader`, a private candidate searcher SHALL enumerate the unscored disjunction of complete analyzer-specific lexical requirement branches. A strict or fuzzy branch SHALL require every term retained by that analyzer; a relaxed branch SHALL apply the same minimum-term rule as the final query. A branch that folds away every term SHALL be absent. A whole-query analyzer-token signature equivalent to the standard branch MAY share that branch; an unavailable analyzer and every CJK dictionary branch SHALL remain independent. Analyzer scope, exclusions, domain constraints, and optional expansion terms SHALL remain absent from that candidate query. The searcher SHALL inspect at most 4,097 matches per child. A child that exhausts at 4,096 documents or fewer SHALL expose copied and sorted internal identities as a zero-score filter to the unchanged scoped query in that same reader; a complete empty set SHALL become MatchNone. The 4,097th match SHALL become a zero-score MatchAll filter so that the unchanged scoped query remains exhaustive for that child. Internal identities SHALL NOT cross an `IndexReader`, cache, or request boundary. The unchanged scoped query and native alias SHALL remain authoritative for identities, ordering, BM25 scores, field scores, totals, child concurrency, merge, status, errors, and cancellation. An explicit diagnostic explanation SHALL retain the exhaustive scoped query so its explanation tree is unchanged. Cancellation, a missing identity, or candidate construction, iteration, or close failure SHALL NOT become a truncated success.
* Public search SHALL reject queries above 512 Unicode runes or 32 combined required and excluded parsed terms before retrieval. The interactive search pipeline SHALL enforce a 1.8-second end-to-end processing deadline and preserve completed local results when peer work reaches its deadline. The public root portal SHALL use the deadline-bounded global local-plus-peer search; shard progress SHALL stream only through `/yacysearch.ndjson`, whose clients consume intermediate local samples without canceling peer retrieval in the HTML path. One remote fan-out SHALL resolve one immutable self-seed snapshot for all selected peers. YaCy `resource=local` and admin `scope=local` SHALL never use swarm or external web search. Every Tavily search depth SHALL use global local-plus-peer retrieval and SHALL permit web search only according to the effective operator fallback policy. Privacy-permitted `enabled` web search SHALL use an ordered miss cascade: exact/morphological local retrieval with any selected swarm search; one bounded local-exact rescue when that exact stage is incomplete and carries no primary result, or bounded local fuzzy recovery when it completes with an honest miss; then web search if the selected local path also misses. The rescue and fuzzy paths SHALL be mutually exclusive. The `always` mode SHALL start web work alongside local and peer work on every eligible query and SHALL rank-fuse and deduplicate completed primary and web rankings. The complete exact local-plus-swarm and peer-evidence stage SHALL receive at most 600 milliseconds before a sequential fallback or 1,400 milliseconds when web search is already running in parallel; local-exact rescue SHALL receive at most 150 milliseconds except when exact-stage capacity exhaustion selects a capacity-only budget of at most 500 milliseconds; fuzzy recovery SHALL receive at most 150 milliseconds. The hedged web stage SHALL use the shared 1.8-second deadline with 100 milliseconds reserved for assembly. Conditional supplementation SHALL reserve one second for web work when the caller deadline permits, and bounded local recovery MAY run concurrently. Engine fetch-and-parse work SHALL admit at most eight attempts process-wide. An unavailable engine set SHALL be exposed as a recoverable web partial failure rather than an indistinguishable honest miss. Provider diagnostics SHALL use stable failure categories and SHALL NOT log the submitted query or provider request URL.
* A Tavily-compatible search that retrieves zero rows from its sources, carries at least one lost-source partial failure, and retains a live original caller context SHALL return HTTP 409 with `Retry-After: 1` and the existing detail-only error envelope and `search_unavailable` code. Availability SHALL be decided on the rows the sources returned, never on the rows remaining after the caller's own date, domain, or exact-match filters. A partial failure that describes only the shape of the caller's query, such as a swarm fan-out holding no word hash, SHALL NOT count as a lost source. A child or source deadline while the original caller context remains live SHALL use that retryable availability response. Cancellation or a deadline inherited from the original caller SHALL retain the infrastructure-error path. A complete honest miss SHALL remain HTTP 200 with an empty result list, a request whose own filters retained no retrieved row SHALL return HTTP 200 with an empty result list, and a row-bearing partial response SHALL remain HTTP 200. HTTP 503 on this surface SHALL be reserved for capacity and admission refusals.
* Interactive retrieval SHALL cancel cooperative work before its hard response deadlines so completed partial results can survive. When the hard deadline and a completed pipeline outcome are both observable, the already queued outcome SHALL be consumed before a synthetic timeout; unfinished work SHALL NOT receive additional time. A contended storage view SHALL stop waiting for the global storage gate when its request context ends. Conflicting multi-shard updates SHALL stop new fast-path writer admission and serialize with context-aware writer preference while retaining shared layout access, so ordinary Views continue against committed snapshots; compaction and layout mutation SHALL retain exclusive quiescence. The immutable served-result denylist snapshot SHALL remain available after a completed search stage's context ends. Public search surfaces SHALL admit at most 16 concurrent requests. Interactive retrieval pipelines, retained exact local-plus-peer stages, local-exact rescue stages, and retained fuzzy local stages SHALL each execute process-wide at a concurrency derived from the available processor count with a floor of four. An admitted request SHALL wait for an outer pipeline slot only within a bounded admission wait that leaves the widest primary stage its complete budget, and SHALL be reported as capacity exhaustion rather than a deadline when that wait elapses while the caller's own deadline has not. Exact-stage capacity rescue SHALL wait for its rescue slot only within its 500-millisecond stage context. The disk-backed local index SHALL admit `max(1, GOMAXPROCS)` native Bleve page reads per process and MAY wait for that admission only within its current request context. It SHALL acquire immediately before the native alias page call and release immediately after that call returns. Document count, presence, projection, filtering, evidence hydration, missing-document filtering, and result mapping SHALL NOT retain native read admission. A complete scan SHALL reacquire admission per native page. A canceled fuzzy dictionary SHALL return after at most its active underlying dictionary step and normal close, SHALL perform no later dictionary step, and SHALL leave no detached query goroutine retaining native admission. Other inner admissions SHALL remain nonblocking. A separate nonblocking four-slot admission SHALL bound remote branches and SHALL remain held until remote search itself returns, including after federated retrieval releases an exact-stage slot with a completed local answer. Each outer or inner stage SHALL retain its own admission until its directly wrapped call exits. Only cancellation or a deadline inherited from the caller SHALL return an infrastructure error. Endpoint-owned outer deadline, capacity, and operational failures SHALL preserve any completed response and become classified partial failures; inner exact, local-exact-rescue, fuzzy, remote-stage-admission, and web-provider failures SHALL follow the same recoverable rule so later stages can recover. A page-one or extension refresh classified as incomplete by an outer, exact, local-recovery, remote-stage-admission, or provider infrastructure failure MAY reuse an unexpired nonempty session even when a degraded web-only branch returned rows; a global request MAY also use an equivalent unexpired local session when no exact global session exists. The returned request SHALL retain its requested scope, no synthetic global session SHALL be stored, and reused sessions SHALL carry the current partial failures without replacement, truncation, or TTL extension. A genuine zero-result local answer carrying only ordinary peer failures SHALL remain an honest miss and SHALL replace the session, as SHALL an empty response without failures. A zero-result response that carries a partial failure or whose availability never settled SHALL be reported to public search surfaces as an answer the node cannot vouch for, using an advisory availability header and, on RSS, a `yacy:partialFailure` element in the `yacy` namespace; the HTTP status, response fields, and element ordering that a compatible YaCy client parses SHALL NOT change, and a zero-result response whose sources all answered SHALL carry neither signal. Query logging and search metrics SHALL observe the bounded response returned to the caller rather than a late inner completion. When query logging is enabled, incomplete responses SHALL additionally record the total partial-failure count and at most eight ordered unique failure sources; aggregate mode SHALL NOT record query text.
* Per-process search admissions SHALL be treated as overload protection, not as
  evidence that one process can satisfy an arbitrary burst. A deployment that
  claims a simultaneous-request latency budget SHALL measure cold synchronized
  capacity on its actual corpus and CPU allocation with queue time included and
  SHALL provision enough independent read capacity that no process exceeds its
  validated bound. A read tier intended for hundreds of simultaneous requests
  SHALL give every replica independent processor and I/O capacity, an
  independently owned immutable search generation, and a query-ready document
  projection; SHALL route only among ready replicas inside the freshness bound;
  and SHALL retain the latency objective with one replica unavailable. Replicas
  SHALL NOT share one live mutable Scorch directory. A replicated-read runtime
  or transport boundary SHALL require a separate accepted ADR and synchronized
  Docker, systemd, and package changes before implementation.
* Completed local, peer, and web rows SHALL be preserved symmetrically when a sibling source fails or loses a cancellation race.
* Remote query work omitted by call or response budgets SHALL be recorded as a local budget failure. Completed peer failures SHALL remain attributable after a local decoding limit is reached. A fully queried empty answer SHALL remain complete; omitted query-bearing work SHALL NOT establish exhaustion.
* Ingest authorization SHALL distinguish confirmed lease loss from operational authorization failures. Only confirmed loss SHALL return FailedPrecondition and revoke a crawler grant; context, storage and other non-lease authorization failures SHALL remain retryable without revoking a valid grant.
* The served-result denylist SHALL load its immutable snapshot at startup and SHALL publish a changed snapshot after a successful mutation or a durable reconciliation. An add whose durable state cannot be read SHALL fail closed by including the requested entry; an indeterminate remove SHALL retain the prior policy. Request-time filtering SHALL NOT scan persistent storage or iterate every configured domain for each result.
* Canonicalizable exact URL denylist rules SHALL match the shared canonical URL identity in served results and crawl admission. Persisted raw aliases SHALL remain individually removable, and removing one alias SHALL NOT unblock another retained alias. Domain suffix rules and literal matching for values outside canonicalization SHALL remain supported. Additions SHALL validate both retained raw rules and the canonical outgoing policy against the shared contract limits within the serialized mutation, before durable or visible state changes. Rejected additions SHALL leave both unchanged. Legacy oversized policies SHALL remain readable and removable without automatic pruning. The receiver SHALL verify the existing wire revision before compiling canonical match indexes.
* Admin Crawler SHALL show pending URL totals and bounded active/waiting URL samples reported by the crawler's persistent frontier. A stale worker report SHALL be shown as stale and SHALL NOT be presented as a live queue measurement. The node SHALL NOT show or clear a node-owned crawl-order queue.
* The same durable URL/domain denylist SHALL be the crawler admission policy.
  Before a current crawler opens its order stream, the node SHALL provide one
  canonical revisioned snapshot and the crawler SHALL fail closed until that
  snapshot validates. Ordinary heartbeats SHALL transfer a full body only when
  the revision changes; a missing or invalid later update SHALL NOT replace the
  last valid snapshot. Exact URLs and domain suffixes SHALL be checked before
  seed or discovered-link frontier admission and around every HTTP, sitemap, and
  browser fetch, including its final redirected URL. The policy SHALL remain
  bounded to 4,096 entries and 1 MiB and SHALL NOT introduce a second operator
  setting or environment variable.
* The crawler SHALL fetch page and robots URLs in `yago-crawler`; the node SHALL NOT fetch crawl targets. A process-wide page-worker limit SHALL bound concurrent frontier claims independently from the active-run limit, and each URL attempt SHALL have a five-second wall-clock deadline. A robots network request SHALL be bounded to two seconds after host admission; concurrent requests for the same origin SHALL share one load. An unreachable robots file SHALL deny that origin and cache the result for at most 24 hours; crawler shutdown cancellation SHALL NOT populate the cache. Deadline expiration SHALL settle or retry that URL and release the worker. The crawler SHALL persist fetched batches to its outbox before settling pages and SHALL dispatch them in a separate sender so node acknowledgment latency cannot occupy page workers. The node SHALL receive bounded heartbeat reports of active URL, stage, and elapsed time, plus up to four next waiting URLs per run and 64 per worker with queue state, wait reason, and eligibility time. The Admin Crawl page SHALL show at most eight current URLs and four next waiting URLs per run. A fetched page remains in the crawler-owned frontier until its durable outbox mutation is acknowledged; no crawl-order lease is involved.
* Search-result URLs SHALL update aggregate search-demand records keyed by topic and
  canonical URL. Clicks SHALL update the same records. Optional web-search results
  SHALL write demand asynchronously outside the response deadline. A crawler SHALL
  read demand using an incremental cursor and SHALL decide which URLs to enqueue.
  No node search path SHALL publish a crawl order or wait for a crawl worker.
* Public paging SHALL cache an initial 50-result assembled window plus one materialized lookahead row and extend it on demand in 50-result blocks with the same one-row lookahead up to the 500-result safety horizon. Extensions SHALL preserve the cached prefix order, append only unseen result identities, and keep extending after a short deduplicated window while the backend reports deeper matches. A failure-free response that explicitly closes the backend total or adds no new identity MAY prove exhaustion and reduce the estimate to the materialized prefix. A classified incomplete extension, a response carrying retrieval partial failures, an operational refresh error, or merely reaching the safety horizon SHALL preserve the estimate and remain non-exhaustive. Public portal page links SHALL use only materialized availability, SHALL preserve an explicitly requested non-exhaustive page, and SHALL redirect beyond the last materialized page only after authoritative exhaustion. Each session SHALL publish an immutable visible window so recent-success recovery never waits behind an active deep-page extension. The paging cache SHALL retain at most 128 sessions and 32 MiB in byte-aware LRU order, reconcile extension growth, purge expired entries on access, deeply detach retained payloads, and serve but not retain an entry that exceeds the budget by itself.
* Persistent full-text index search and document hydration MAY run concurrently with ingest, but index, delete, and batch mutations SHALL be serialized to bound concurrent segment memory and preserve mutation completion order. One batch mutation SHALL persist at most four Bleve shards concurrently, SHALL attempt every touched shard, SHALL wait for every attempt, and SHALL report the lowest-shard failure regardless of completion order. An empty cached-index batch SHALL be a strict no-op without backend delegation or cache invalidation. Every nonempty cached-index batch SHALL invalidate after its mutation attempt even when that attempt reports an error, because an earlier fallback document or Bleve shard can already be durable.
* Before search listeners open, the persistent Bleve backend SHALL warm the `_analyzer`, title, headings, anchors, body, and URL term dictionaries on every shard by reading field cardinality without a query term, result collection, document hydration, or corpus scan. The warmup SHALL stop opening dictionaries when its fixed 15-second context expires and SHALL aggregate recoverable dictionary open or close failures into one warning.
* Local ranking SHALL build a bounded strict all-term lexical candidate set before document evidence is loaded. A query with at least three distinct terms SHALL additionally build a relaxed branch requiring the ceiling of 60% term coverage; one- and two-term queries SHALL remain conjunctive, and strict matches SHALL rank before relaxed-only matches. A coverage rule requiring at least two of n optional terms SHALL visit only documents containing one of the n minus the requirement plus one terms with the lowest document frequency, SHALL stop evaluating a document once the remaining terms can no longer meet the requirement, and SHALL return the same documents and scores as the complete coverage disjunction. A non-facet strict pass SHALL skip relaxed retrieval only when it fills the requested result window and reports a strict total greater than that window; an exact pagination boundary SHALL retain relaxed retrieval. Pseudo-relevance expansion SHALL remain bounded and drift-controlled, SHALL NOT reduce either branch's coverage rule, and SHALL skip its second pass when the smaller of the requested result limit and its fixed 50-result activation ceiling is already full. Strict, relaxed, and fuzzy candidate plans SHALL coalesce analyzer scopes only when their actual query-token sequence equals the standard analyzer sequence; an analyzer that transforms or drops a term and every CJK dictionary term SHALL retain a dedicated clause. Serving, explanation, and learned-model training SHALL use the same local retrieval, bounded RM3, and lexical-evidence sequence.
* Candidate retrieval SHALL NOT retain raw document bodies or request Bleve term-vector locations. Disk candidate-only retrieval SHALL use a stored, non-indexed, size-bounded projection for ranking, post-filters, facets, and leading snippets; body-dependent constraints, malformed projections, and compatible legacy indexes MAY fall back to the full stored document. Stored-candidate presence SHALL inspect at most the requested result window through one ordered document snapshot and SHALL inspect another bounded window only when missing or filtered candidates require continuation; backend overfetch beyond those windows SHALL remain lazy. Within one snapshot, location and exact-row presence phases SHALL preserve input order and read distinct physical vault shards concurrently through no more than one owner per touched shard; one bbolt transaction or bucket SHALL NOT be shared between readers. A location row SHALL NOT substitute for presence of the exact ordered document row, and legacy rows SHALL retain their compatibility path. Stored-document evidence SHALL be limited to the leading ten local results per pass, SHALL preserve completed candidates when its deadline expires, and SHALL enrich later visible paging rows without changing their order. Adjacent exact-surface requirements SHALL carry full proximity confidence; analyzer-equivalent requirements SHALL carry lower confidence, preserve original query gaps, and receive no word-form credit during fuzzy recovery. One CJK requirement whose analyzer-position unigram/bigram groups form one coherent contiguous source sequence MAY receive the lower analyzer confidence; alternatives from scattered positions SHALL NOT form evidence, and adjacent exact CJK requirements whose byte offsets touch SHALL remain exact. A quoted phrase SHALL add only a bounded positive preference when its analyzer-normalized terms occupy their original stored position gaps in one field; it SHALL NOT exclude other all-term matches or reorder the unvalidated tail. Explicit position consumers SHALL cap matched locations per field and analyzed component. Final public results SHALL discard ranking-only position maps and learned-only field scores before session caching while retaining the independently capped body query spans; explicit explain requests SHALL retain their field scores and diagnostic trees.
* Retrieval that needs per-field ranking scores SHALL score each field leaf without building Bleve's diagnostic explanation text; only an explain request SHALL build that text.
* Local `include_domains` retrieval SHALL add a safe URL-field candidate prefilter before bounded Bleve collection, followed by authoritative stored-host suffix filtering. A domain without an analyzable URL token MAY bypass the optimization to preserve recall.
* The built-in public portal, the default operator results theme, and `/yacysearch.html` SHALL render at most six human-readable reasons for each result. The ordered list SHALL begin with local, peer, or web provenance and MAY add only positive title, heading, ordered-proximity, authority, freshness, or multi-source evidence already present on that result. Reason generation SHALL NOT execute another retrieval, call a provider, alter ranking, or add a Tavily-compatible response field.
* The live lexical ranking profile SHALL expose exactly 13 operator-safe coefficients from one catalog: title, anchor, heading, URL, and body field boosts; host authority, freshness, content quality, and short-URL priors; ordered and unordered proximity; lexical blend; and original-gap agreement. Saved values SHALL affect the next search, participate in cache identity, and share validation, persistence migration, tuning, and Admin metadata. Local rows SHALL derive term coverage and proximity from analyzer-aligned document positions. Peer, web, and legacy-RWI rows without authoritative positions SHALL derive visible title, snippet, and decoded-URL coverage plus ordered and unordered proximity from the bounded analyzer pass. Only invalid, empty, or un-analyzable visible text, unavailable analyzer infrastructure, and rows whose analyzer pass cannot finish before cancellation or deadline SHALL retain the bounded structural rule. The peer profile scorer SHALL continue to apply its prepared term evidence to title and decoded URL; web URL validation SHALL remain an admission constraint independently of final analyzer evidence. Candidate windows, evidence confidence, relaxed admission, RM3 drift controls, source fusion, diversity, graph damping, safety thresholds, and search deadlines SHALL remain fixed algorithm or safety policy rather than runtime weights. Learned feature weights SHALL change only through held-out model promotion or rollback.
* Learned ranking SHALL run in-process in pure Go on CPU, SHALL NOT require an external API, sidecar, separate trainer, native plugin, or dynamic model runtime, and SHALL preserve a complete lexical path when no learned model is active.
* Learned ranking SHALL use a versioned fixed feature catalog, an explicit evidence-presence mask, bounded model size and candidate windows, persistent active and rollback snapshots, and compare-and-swap activation. Current model formats SHALL exclude missing evidence from robust statistics and linear contributions, build tree thresholds from observed values only, and give a tree zero contribution when its path reaches a missing split. Legacy model readers SHALL preserve their original zero-imputation and tree-routing behavior.
* Learned scoring SHALL reorder at most the configured leading fused candidate window regardless of local, peer, or web provenance. A row without any known ranking evidence SHALL keep its fused slot, and missing evidence SHALL retain the active model format's missing-value semantics. Rows after the candidate window SHALL remain unchanged. Global serving SHALL request the same bounded candidate window as local serving and SHALL NOT add provider calls or over-fetch candidates solely for learned scoring.
* Learned model promotion SHALL compare the proposal with both lexical ranking and the active incumbent on one frozen candidate pool, SHALL require at least 20 independent held-out query clusters and a non-negative 95% cluster-level paired-bootstrap lower bound, SHALL include chronological evidence when timestamps are present, and SHALL reject recall, discounted top-rank safety/spam exposure, named-slice, or rerank wall-latency regressions. Peer-traffic and timeout metrics SHALL be unavailable when not measured and SHALL gate promotion only when both compared arms measured them.
* Click-derived ranking evidence SHALL be tied to a short-lived authenticated impression containing the exposed result identities, positions, and measured propensities; only bounded aggregates SHALL be retained. The response path SHALL wait at most 50 milliseconds for optional impression preparation and persistence and SHALL retain at most four context-insensitive tasks until they return. Capacity, a planning timeout, or a persistence error returned within the budget SHALL preserve the original order without capture metadata; persistence pending at the deadline SHALL continue independently in its retained slot until it returns. A completed task SHALL return its admission slot before publishing its terminal outcome, while shutdown SHALL continue to join the task through outcome delivery or abandonment before storage closes. A click SHALL wait for the matching in-flight persistence outcome before token validation. An emitted token whose persistence fails SHALL remain rejected until expiry in a bounded registry; at registry capacity new impression preparation SHALL fail without issuing a token. A comparable active revision SHALL be team-draft interleaved with the lexical baseline for online comparison; otherwise the node SHALL use adjacent FairPairs. Only statistically confident FairPairs winners SHALL become implicit relevance judgments, and team-draft credit SHALL NOT become qrels.
* Domain authority SHALL use a bounded citation sample and SHALL allow an operator to persist at most 256 canonical trusted domains or IP literals with a TrustRank blend in `[0,1]`. The default trusted set SHALL be empty. Authority, spelling, enabled swarm morphology, and YaCy host-link signals SHALL refresh from one full-corpus pass, and the next periodic pass SHALL wait, after the previous pass finishes, its complete interval or nine times that pass's busy scan time, whichever is longer. Busy scan time SHALL exclude pacing rests. The pass SHALL briefly fence document admission to capture the last key of both the legacy and admission-ordered document partitions, SHALL read through those boundaries in batches of at most 16 documents, SHALL hold the document scan admission only while it reads one batch, SHALL release each storage View before document decoding and analysis, SHALL rest for an equal time after each 100 milliseconds of busy scan time, SHALL end a rest on cancellation, SHALL defer later admissions to the next pass, and SHALL NOT make ingest writers yield as though it were an interactive read. Boundary acquisition SHALL honor cancellation. The last successfully completed bounded signal set SHALL replace one atomic vault checkpoint and SHALL load before search listeners open. A checkpoint completed within the refresh interval SHALL delay the first scan only until its original due time; a stale, future-dated, morphology-incomplete, or host-link-incomplete checkpoint SHALL remain usable while an immediate replacement scan runs. Failed or cancelled scans SHALL NOT replace the checkpoint. A periodic pass SHALL NOT scan when no stored document write has completed since the start of the last successful pass in the same process. A failed or cancelled pass SHALL NOT record its starting write state. Policy changes SHALL recompute authority immediately from the retained citation sample without starting another corpus pass or changing the corpus completion time.
* Publication, modification, first-seen, and content-change times SHALL remain
  distinct. An unknown publication time SHALL remain empty through storage,
  result projection, JSON serialization, and human display; fetch or index time
  SHALL NOT be substituted for it, and year 1 SHALL NOT be rendered as a date.
* Duplicate consolidation SHALL use persistent content identities and clusters. Similar unclustered results SHALL NOT be hard-deleted by request-time text fingerprints.
* Document ingest SHALL cluster and index the canonical committed document, including merged lifecycle dates and inbound anchors. Every accepted duplicate URL SHALL remain stored. Admin deletion, quota eviction, redirect purge, and crawl tombstones SHALL remove the document's index, outbound-anchor, and cluster lineage and SHALL refresh any surviving representative.
* The redirect purge SHALL read the stored corpus in batches of at most 100 documents. It SHALL release the scan admission between batches. It SHALL keep a versioned checkpoint in the node vault. A complete pass without a failed lineage removal SHALL record completion for the current rule version. Later boots SHALL skip the scan until the rule version changes. An interrupted pass SHALL resume from the last recorded position. A failed corpus read SHALL clear the position, and the next boot SHALL start a new pass.
* A retained published URL fingerprint SHALL be the bounded repair source for its derived content-cluster membership. Normal lookup and candidate matching SHALL treat a missing cluster projection, or one whose visible members omit that URL, as absent. The next replacement or deletion of that URL SHALL use the ordinary durable transition under the existing URL, candidate, and projection reservations to restore or clear its membership. Repair SHALL inspect only the touched fingerprint and bounded cluster members, SHALL NOT scan the cluster collection, and SHALL NOT let structural absence alone defer unrelated rows in the same ingest microbatch. A replacement SHALL reuse the prior cluster only while visible membership after earlier plans in the same batch leaves member capacity and otherwise SHALL choose a deterministic distinct cluster. Malformed stored rows SHALL remain errors.
* Replacement and deletion SHALL persist replay evidence before changing content-cluster projections. Reconciliation SHALL prepare postings, publish the fingerprint, and clean prior projections in one idempotent vault update; the persisted evidence SHALL remain available through dependent document and search-index writes until finalization. A partial cross-shard update SHALL be repaired by replaying that evidence.
* Existing URL-keyed document rows SHALL remain readable after upgrade without a bulk migration. New URL admission SHALL append an uncounted composite admission-and-URL row before publishing its URL locator. A missing, malformed, orphaned, or identity-mismatched row SHALL NOT poison later ingest; it SHALL remain invisible and a later ingest SHALL repair it through a new row before replacing the stale locator. Candidate presence checks SHALL validate the expected composite key without decoding the document body. URL and scan-boundary waits SHALL honor cancellation.
* Stored-document exclusion SHALL use fair exact normalized-URL boundaries rather
  than a fixed hash-stripe set. Multi-URL callers SHALL remove repeated identities
  and acquire the remaining boundaries in sorted order. Cancellation SHALL remove
  a waiter or release an admission won concurrently with cancellation. The
  registry SHALL retain at most 4,096 idle boundaries while allowing referenced
  boundaries to remain until their final release.
* Crawl ingest SHALL order live pages and tombstones by their stable observation identity and time per source URL across separate deliveries. It SHALL persist the newest completed observation after its side effects and before acknowledgement, skip older observations, and acknowledge a committed retry without replaying its effects.
* The node SHALL coalesce at most 64 ready crawl-ingest deliveries and 64 MiB of their encoded JSON in arrival order for grouped document, index, metadata, posting, and stale-sweep work. A partial group SHALL wait no longer than ten milliseconds and SHALL stop waiting when its context is cancelled.
* One grouped crawl ingest SHALL replace outbound-anchor sources in ordered groups of at most 16. Each replacement SHALL aggregate all changed-source contributions once, project affected stored documents in sorted pages of at most 16 exact target URLs, and SHALL hold no unrelated URL boundary. A projected stored target SHALL be offered to the index only when its stored inbound anchors change, a replaced source previously published it, or its retained inbound anchors include a replaced source; a target whose retained anchors stay unchanged and contain no replaced source SHALL NOT be re-indexed. A target mutation transaction SHALL contain at most 32 physical rows and 8 MiB of encoded keys and values; byte pressure MAY split one target page across transactions. After every target page has been stored and its documents offered to the index, the at-most-16 sorted final publication rows SHALL be divided into deterministic subtransactions whose conservative encoded ceiling is at most 64 MiB; one source row above that ceiling SHALL fail before target projection. A storage-capacity, page, or index failure SHALL leave every prior publication authoritative. A later publication-subtransaction failure MAY leave earlier source rows committed and later rows unchanged. Either failure SHALL redeliver the original ingest group before later metadata, postings, or acknowledgements advance; replay SHALL recompute the remaining aggregate and converge idempotently.
* An outbound-anchor replacement SHALL change only the inbound anchors contributed by its replaced sources. Anchor text submitted with a stored target document from any other source SHALL remain on that document until a later submission of the target replaces it; submitted anchor text from a replaced source SHALL be superseded by that source's current anchors.
* Safety filtering, persistent cluster consolidation, diversity, host crowding, requested date ordering, and paging SHALL run once after learned scoring.
* Peer-supplied results SHALL be capped at the requested row count, and reported remote totals SHALL count deduplicated rows in hand rather than peer-claimed join counts. One federated query SHALL retain at most 8 MiB of peer response data, 1,024 metadata rows, and 8,192 index-abstract hashes across all exact and morphology passes; it SHALL start at most 32 peer HTTP attempts in total. Ordinary peer fetches SHALL additionally admit at most 32 attempts process-wide. Multiword speculative abstract jobs SHALL consume at most 20 of the per-query attempts and additionally share eight process-wide morphology slots inside the ordinary ceiling, so one expanded query cannot occupy every ordinary slot; single-word variant and secondary metadata calls use the total and ordinary process ceilings. Peer response work SHALL reduce through a bounded stream. Local admission or response-budget exhaustion SHALL NOT lower peer reputation. Every emitted peer row SHALL visibly contain exact or single-analyzer morphological evidence for every content term in its title, snippet, or decoded URL. Up to three otherwise-unmatched peer URLs MAY gain visible evidence from bounded cached or fetched page text; matching pages SHALL receive an excerpt containing the complete evidence span. Confirmed mismatches, fetch failures without visible evidence, disabled-fetch rows, and unmatched rows beyond the rescue cap SHALL be removed before zero-result recovery and before web-result fusion, and reported totals SHALL be adjusted; in `always` mode the provider request MAY already be in flight concurrently. Content/script evidence SHALL take precedence over an untrusted peer language label, and all terms SHALL match within one analyzer branch. Fetch concurrency and fetched-text cache memory SHALL be process-wide and bounded. `verify=false` SHALL skip network rescue but SHALL NOT bypass visible-evidence admission; `verify=cacheonly` SHALL never initiate a fetch.
* A resource-producing `/yacy/search.html` request to a Yago peer MAY negotiate namespaced query-match evidence version 1 and SHALL carry the exact normalized wire requirements used to interpret response ordinals. An index-abstract-only request SHALL NOT negotiate evidence. A cooperating peer SHALL derive evidence only from a locally stored document and SHALL key it by the returned resource hash. One request SHALL inspect at most 32 resource candidates, 2 MiB of stored source, 128 KiB of retained base64 wire values, and 100 milliseconds; one document SHALL inspect at most 512 KiB. One resource SHALL retain at most a 2 KiB snippet, 128 snippet ranges, 128 absolute body ranges, five named fields, 32 requirement entries per field, 64 positions per requirement, 256 positions in total, and 16 KiB of JSON before base64 encoding. The receiver SHALL independently validate the registered analyzer, visible-script compatibility, resource identity, exact request ordinals, UTF-8 boundaries, monotonic ranges and positions, allowed fields, and every bound before ranking. A missing, unsupported, malformed, or incompatible extension SHALL leave the existing bounded visible-field analyzer available. For a primary request without a URL allowlist, the serving peer SHALL enable analyzer-backed recall only when the exact query-hash multiset equals the word hashes of those wire requirements; a URL-bounded secondary request SHALL remain confined to its explicit resource allowlist. The serving peer MAY then use the validated wire requirements for its bounded analyzer-backed candidate search, merge analyzer-ranked metadata before deduplicated legacy RWI rows under the ordinary result cap, and then derive evidence independently for the merged rows. Only the requester MAY subsequently apply its local one-to-one single-word ordinal mapping to the original ranking requirement. Unsupported constraints or analyzer-search failure SHALL leave the exact RWI response intact. When duplicate peer rows identify the same URL, rank and reputation contributions SHALL remain fused independently while the retained row upgrades to the strongest authoritative analyzer, snippet, body-range, and field-position payload before final ranking. Stock YaCy requests and responses SHALL remain unchanged.
* Every negotiated query-match evidence item SHALL explicitly list the complete analyzer-relevant ordinal set and the subset absent from all analyzed fields. The position allocator SHALL retain at least one witness for every present relevant ordinal before additional positions. The receiver SHALL reproduce the analyzer-relevant set locally and reject any item whose present and absent ordinals do not form its exact non-overlapping partition.
* The node SHALL expose a Tavily-compatible `POST /search` endpoint backed by exact/morphological local search, YaCy/yago peers, mutually exclusive bounded local-exact rescue after an empty incomplete exact stage or local fuzzy recovery after an honest miss, and the optional DDGS provider. Every supported depth SHALL use the shared global local-plus-peer pipeline. DDGS SHALL supplement fewer than 100 verified unique primary candidates before pagination in `enabled` mode, with the applicable bounded local recovery running concurrently. `always` SHALL start web retrieval alongside primary retrieval. It SHALL be a drop-in Tavily Search API surface: it SHALL return only Tavily-shaped fields, SHALL NOT carry yago-specific provenance markers, and SHALL be search-only, not browsing result pages.
* Tavily-compatible JSON request bodies SHALL be limited to 64 KiB and SHALL contain exactly one JSON value. Raw-content search, extract, crawl, and map SHALL require an authenticated raw scope, admit at most four requests process-wide, run for at most 30 seconds, and cap both retained response data and encoded output at 16 MiB. One live fetch SHALL default to the 4 MiB per-fetch response ceiling, SHALL accept a lower configured limit, and SHALL reject an over-limit page rather than parsing a truncated document. Crawl and map SHALL attempt at most 200 pages per request; map SHALL retain discovered URLs without page text.
* A default Tavily-compatible search result SHALL contain `title`, `url`, `content`, `raw_content:null`, and a bounded score that decreases with served rank. It SHALL NOT expose internal source provenance. `published_date` SHALL be emitted only for news and normalized to `YYYY-MM-DD`; favicon and image fields SHALL follow their request flags and image entries SHALL use URLs or described objects as requested. A successful response SHALL carry `request_id`. Every error response SHALL contain only `detail.error`, without a request ID or a second Yago error object.
* Tavily-compatible search SHALL accept `first_seen_start` and `first_seen_end`, a yago extension with no upstream Tavily equivalent, encoded as inclusive `YYYY-MM-DD` dates whose end bound covers the whole end day, and SHALL refuse a malformed or reversed first-seen window with the same detail-only HTTP 400 envelope as `start_date` and `end_date`. The window SHALL bound the time this node first saw a document and SHALL remain independent of publication: `published_date` SHALL keep reporting only a credible publication date and SHALL NOT be substituted from the first-seen time, a first-seen bound SHALL NOT be produced implicitly by `time_range`, `days`, or `topic`, and SHALL NOT reshape freshness ranking, which decays publication age. Both bounds SHALL be applied over the stored document, SHALL keep the disk backend's hit loop hydrating far enough to report an honest total, and SHALL be part of the local result-cache identity. A document carrying no first-seen time SHALL NOT qualify under an active first-seen bound. First-seen SHALL remain a property of this node's own index, because peers neither send nor receive it: retrieval SHALL stay local-plus-peer, a served row this node does not hold SHALL drop under an active first-seen bound, and a window that retains no row SHALL return HTTP 200 with an empty result list rather than a failure. A first-seen-bounded request SHALL NOT consult the external web-search provider, whose rows carry no first-seen time and would all drop, and SHALL therefore seed no crawl URLs from that provider.
* Tavily-compatible `basic`, `fast`, and `ultra-fast` search SHALL use global local-plus-peer retrieval with `verify=false`; `advanced` SHALL use the same global retrieval with `verify=ifexist`. With click-exposure randomization disabled, equivalent root-portal and Tavily `basic` text requests SHALL preserve the same canonical URL order after cluster deduplication. Equivalence SHALL require the same query, parsed filters, false safe-search policy, result limit, and effective web-fallback consent. The Tavily score field MAY encode served rank but SHALL NOT reorder the canonical rows.
* The public root portal SHALL use `verify=false`. Remote rows SHALL be eligible for display when the peer-supplied visible text supports the query; portal rendering SHALL NOT fetch result URLs to verify snippets. Tavily `advanced` retains its separate `verify=ifexist` behavior.
* In `explicit` web-fallback mode, the public portal SHALL require its unchecked-by-default web-search consent checkbox before sending that request to an external provider. The consent SHALL apply to that query and its pagination and SHALL NOT override an operator policy of `disabled`; `enabled` and `always` SHALL retain their operator-selected behavior.
* Tavily-compatible extract SHALL accept one URL or at most 20 URLs, default to basic Markdown, permit one through five chunks only with a query, and accept a timeout from 1 through 60 seconds with depth-specific defaults of 10 and 30 seconds. Each stored-document lookup SHALL last at most 250 milliseconds. When guarded fetch-on-extract is enabled and the request budget remains, an uncached URL or a lookup deadline SHALL proceed to direct fetch within that remaining budget. An exhausted request deadline, disabled fetch path after a lookup deadline, or direct-fetch failure SHALL become a per-URL failure and SHALL preserve completed URLs in an HTTP 200 response; a non-deadline storage failure MAY remain an endpoint error. Crawl and map SHALL default to depth 1, breadth 20, limit 50, and external links allowed. They SHALL accept depth 1 through 5, breadth 1 through 500, and a positive limit while clipping retained traversal to the node's 200-page cap. Crawl SHALL permit one through five chunks only with instructions. Crawl and map SHALL accept timeouts from 10 through 150 seconds while remaining subject to the node's stricter 30-second hard deadline.
* Tavily-compatible answer generation SHALL remain deterministic and extractive. `auto_parameters` SHALL report normalized topic and depth without intent inference; `country` SHALL be validated without implying a geographic boost; finance SHALL use the general retrieval path. Extract depth SHALL NOT imply a separate extraction engine. Extract queries and crawl instructions MAY select bounded lexical chunks, but instructions SHALL NOT guide traversal and map instructions SHALL NOT alter discovery. The node SHALL NOT claim proprietary semantic reranking, model-guided crawl, upstream Tavily search, or image ranking. When `include_usage` is true, a successful response SHALL report request-local compatible units derived from completed work: executed basic, fast, and ultra-fast searches use one unit and advanced uses two; extract counts complete groups of five successful results with the depth multiplier; map counts complete groups of ten successful pages with the instructions multiplier; crawl adds its mapping and extraction units. These units SHALL NOT be represented as billing, an account balance, external-provider spend, or evidence of an upstream Tavily call.
* Admin-minted API keys holding the required scope SHALL authenticate Tavily-compatible search, extract, crawl, and map in every access mode. Scoped-only enforcement SHALL disable only the optional legacy static token. API-key lookup and last-used persistence SHALL share a 32-slot process-wide nonblocking admission across admin operations and Tavily-compatible search, extract, crawl, and map. Saturation or authentication storage unavailability SHALL return `503` with `Retry-After`; per-key throttling SHALL return `429` with `Retry-After`. Last-used time SHALL be persisted only after per-key rate-limit admission.
* The node MAY query an external DDGS provider according to one operator mode. `disabled` SHALL not install or call the provider, `explicit` SHALL require request-level consent and supplement fewer than 100 verified unique primary candidates, `enabled` SHALL automatically use the same supplementation threshold, and `always` SHALL automatically run alongside local and swarm retrieval for every eligible global query. `always` SHALL NOT weaken local-scope or content-domain gates. The bounded operator-bearing submitted query SHALL be retained separately from the bare local/swarm terms and sent to the provider. Internal Unicode dash punctuation SHALL form word boundaries for local and provider retrieval; a leading ASCII minus SHALL remain exclusion syntax, and structured modifier values SHALL remain intact. DNS-name and IPv4 `include_domains` values SHALL additionally narrow the provider request through `site:` syntax only when the complete URL-encoded expression fits the fixed provider-query ceiling. IPv6 literals SHALL retain the bounded base provider query because DDGS does not define an unambiguous IPv6 `site:` operand. Include domains SHALL narrow the local Bleve URL-field candidate set when an analyzable token exists; otherwise that step SHALL use the complete local candidate path. Returned rows SHALL remain authoritatively filtered by every structured constraint verifiable from their URL, title, and snippet, including normalized DNS or IP domain, site, TLD, file type, in-URL text, and excluded terms. A request with `safe_search=true` SHALL override the configured provider preference for that request, SHALL use the strongest documented filter of an eligible engine, and SHALL exclude engines without an implemented filter before egress. A row fetched under that requirement SHALL retain distinct internal provider-filter evidence through normalization and caching; the common safety boundary SHALL admit that evidence only from external web search, and SHALL continue to reject unknown web rows. Provider-cache identity SHALL include verification mode, the request safe-search policy, and every structural constraint. Internal result provenance SHALL remain `ddgs`; the public portal and Admin SHALL render plain `web`, YaCy HTML SHALL render `[web]`, and Tavily-compatible payloads SHALL carry no provider marker. External web search SHALL be disabled by default and SHALL route outbound queries through the egress guard. Cached provider responses SHALL be normalized to at most 20 rows per query with bounded title, URL, snippet, and provider-filter evidence fields and SHALL share a 4 MiB/256-entry byte-aware cache. When every engine finishes without a verified row, the provider SHALL report an honest empty answer if at least one engine answered, and SHALL report a lost source only when every engine that was not rate-limited failed.
* The node MAY expose, only when an operator explicitly enables it, a public search portal on its public HTTP port, separate from the admin UI, styled after early-2000s Yandex and progressively enhanced so it renders and searches in legacy browsers and on mobile without client JavaScript. It SHALL be disabled by default and SHALL expose only search surfaces, never admin APIs, and SHALL honor the configured query-privacy mode.
* The node SHALL answer YaCy-compatible RWI capacity and status queries, including per-word RWI URL counts and zero-valued wanted-object probes.
* The node SHALL preserve YaCy compact seed compatibility while limiting a decoded seed to 32 KiB, 128 properties, 128 bytes per property key, 8 KiB per generic property or news value, and 256 bytes for its name. Bootstrap import SHALL retain at most 4,096 seeds and 16 MiB. Peer selection SHALL use an owned, mutation-invalidated, context-aware snapshot limited to 4,096 peers and 16 MiB instead of rescanning the complete roster for every search.
* The node SHALL export YaCy-compatible shared blacklist files named in its configured data directory's YaCy settings after peer network-unit authentication.
* The node SHALL export YaCy-compatible peer profile properties from its configured data directory when a profile file exists.
* Shared-blacklist export SHALL admit at most four requests before form parsing and SHALL share a 16 MiB aggregate budget across configuration input, owned list names, list input, and encoded output. Peer-profile export SHALL admit at most four requests, read at most 1 MiB, retain at most 1,024 properties and 1 MiB of owned property data, and encode at most 2 MiB. Either route SHALL return its compatible empty success response instead of partial data after overflow or cancellation.
* The node SHALL export a YaCy-compatible host-link index counted from stored document outlinks per source host, bounded during the shared background corpus pass, retained in its atomic checkpoint, and served from an immutable snapshot without scanning document storage in a peer request.
* The node SHALL record search exposure and click demand as aggregate topic and
  canonical-URL records. It SHALL retain shown and clicked totals plus the latest
  activity times. A focused seed SHALL use the same record shape with an explicit
  focus time. A successful Admin crawl submission SHALL record each submitted
  seed with the crawl name as its topic, or a fixed operator-focus topic when the
  name is blank. Search-demand records SHALL contain no account or browser identity,
  and ordinary logs SHALL NOT include query text or submitted URLs.
* The node SHALL expose search demand through the authenticated
  `CrawlerDataExchange.ReadSearchDemand` RPC with bounded, cursor-based pages.
  The crawler API key SHALL require `crawl:write`. The node SHALL NOT choose URL
  priority, enqueue crawl URLs, own crawler retry state, or write a recrawl time.
* The crawler SHALL own demand weighting, scope selection, frontier persistence,
  fetch ordering, retry and recrawl timing, robots policy, politeness, and content
  removal decisions. The current demand score SHALL decay with a 30-day half-life;
  records without activity in the prior 150 days SHALL not initiate fetch work.
* Fetched page data SHALL be persisted in the crawler's durable outbox before
  transmission. `StreamDocumentMutations` SHALL accept bounded, authenticated,
  idempotent document upserts and URL removals without requiring a crawl-order
  lease or profile. The node SHALL apply accepted mutations to the document,
  full-text, URL-metadata, and RWI stores before acknowledging them. The crawler
  SHALL retry unacknowledged mutations after reconnecting.
* The current crawler SHALL send a removal tombstone for permanent HTTP 404 and
  410 outcomes. The node SHALL remove the affected document, URL metadata,
  postings, and references as one idempotent ingest operation. Other removal
  reasons remain crawler policy and SHALL be represented by a typed tombstone
  reason before automatic deletion is added.
* The node's existing `CrawlExchange` order, lease, heartbeat, and progress
  messages SHALL remain available only during compatibility transition for older
  workers. The current `yago-crawler` SHALL not consume that queue. New search
  exposure and focused-seed requests SHALL reach the crawler through the demand
  feed, never through a node-selected URL order.
* Node HTTP shutdown SHALL reserve part of its fixed total deadline for forced
  connection close and bounded handler drain. An elapsed graceful phase SHALL
  count as a clean stop only when forced close and handler drain both complete;
  unexpected shutdown, close, and drain failures SHALL remain errors.
* Focused crawl requests SHALL be stored as URL and topic demand. The crawler
  SHALL choose frontier state and any later link or sitemap expansion.
* Before frontier admission, the crawler SHALL reject a discovered link whose URL path unambiguously names a disabled parser family or a known unsupported container format. Explicit seeds SHALL remain eligible for one fetch, and extensionless routes, unknown suffixes, and suffix-like query values SHALL remain eligible so response media type can decide routing.
* The node SHALL reject remote crawl work unless a configured policy explicitly allows it.
* The node SHALL return YaCy-compatible empty remote-crawl responses while remote crawl work is disabled.
* The node SHALL return YaCy-compatible crawl receipt retry delays while remote crawl work is disabled.
* Remote crawl SHALL be disabled by default and SHALL NOT advertise the YaCy
  accept-remote-crawl seed capability while disabled. Enabling it SHALL require
  `salted-magic-sim`, a nonempty shared secret, 1 through 256 exact trusted peer
  hashes, and 1 through 256 exact domain or IP-prefix destination entries;
  an address-family wildcard prefix SHALL be rejected. Removing a
  prerequisite or downgrading authentication while enabled SHALL fail
  configuration validation.
* Every remote-crawl environment control SHALL have a matching persisted Admin
  Configuration → Swarm setting with the same default and bounds. The
  environment SHALL remain the bootstrap default, and the effective complete
  policy SHALL apply after restart. Docker Compose, systemd, package examples,
  configuration documentation, and parity tests SHALL expose the same controls.
* An enabled node SHALL observe only locally accepted URL crawl orders and SHALL
  copy eligible URLs asynchronously into a separate durable delegation queue.
  Failure, cancellation, or capacity pressure in that optional path SHALL NOT
  delay, reject, cancel, or remove the authoritative local order. A local worker
  and a remote peer MAY therefore fetch the same URL; ordinary URL and content
  reconciliation SHALL handle that intentional duplication.
* Delegation state SHALL distinguish pending and leased work and SHALL retain
  queue capacity, fixed-window request rates, outstanding leases, lease owner,
  lease expiry, and attempts across node restart. Each trusted peer SHALL have a
  bounded requests-per-minute rate, bounded outstanding lease total, and a
  bounded lease TTL. Expired or reported-failed work SHALL return to pending
  state without extending its original URL scope.
* Feed preparation SHALL inspect at most 100 pending-sequence entries rather
  than linearly decoding the complete order collection. Versioned startup
  reconciliation SHALL rebuild missing or stale pending, expiry, and peer-lease
  state from authoritative bounded order rows in mutation batches. Every normal
  state transition SHALL update the order and its queue state atomically.
* One remote-crawl feed request SHALL return at most 100 single-URL items and
  SHALL run inside a clamped 1-through-20-second budget. Delegation SHALL NOT
  transfer response bodies, a crawl profile, redirects, or follow-up depth.
* A delegated URL SHALL be an absolute hierarchical HTTP or HTTPS URL on its
  scheme's default port without credentials. It SHALL match an exact allowed
  domain or IP prefix. Every DNS answer SHALL be revalidated at staging, lease,
  and receipt time. A domain entry SHALL NOT by itself admit a private answer;
  private addresses SHALL require an explicit matching IP prefix, while
  loopback, link-local, multicast, unspecified, cloud-metadata, and reserved
  destinations SHALL remain denied.
* A receipt SHALL authenticate as the exact trusted leasing peer and SHALL match
  one unexpired lease by canonical URL and YaCy URL hash. Receipt result and
  reason values, encoded and decoded metadata, URL length, and endpoint body
  SHALL be bounded. Only `fill` MAY store the matching URL metadata and complete
  the lease. `unavailable`, `exception`, `robot`, `rejected`, `dequeue`,
  `update`, `known`, and `stale` SHALL requeue it. A replayed, malformed,
  mismatched, expired, or untrusted receipt SHALL NOT create, replace, or extend
  work.
* Remote crawl SHALL preserve the YaCy delay vocabulary: `10` after an accepted
  fill, `3600` for retryable, disabled, authentication, and non-fill outcomes,
  and `9999` for destination-policy rejection. Every decision SHALL use stable
  structured logs and fixed-cardinality metrics. Only warning and security
  outcomes SHALL enter bounded durable Admin events; normal accepted traffic and
  ordinary requeues SHALL NOT consume that history.
* The node SHALL store accepted RWI postings and the URL metadata those postings reference.
* The node SHALL store canonical URL, normalized URL, title, page description metadata, headings, extracted text, language, content type, fetch status, fetch timestamps, content hash, extraction generation, outlinks, available inlink or anchor metadata, and bounded image URL/alt metadata for locally indexed documents.
* Every newly parsed crawler document SHALL carry the shared current extraction
  generation, initially `1`. A missing field SHALL decode as generation `0` and
  SHALL remain readable as a legacy payload. The field SHALL be omitted at zero,
  remain an additive JSON member inside the existing protobuf ingest envelope,
  and SHALL NOT change YaCy peer wire shapes. A material parser or extractor
  change that requires existing content to be fetched again SHALL advance the
  shared generation.
* When PDF page structure is available, text extraction SHALL select the
  content streams of Pages in the current page tree and only Form XObjects
  reachable from their resources instead of scanning every decoded stream. A
  document whose Page objects cannot be resolved MAY use a bounded fallback after
  excluding known non-page, binary, script, attachment, and form-data streams.
  Image data, embedded font programs, metadata, object containers,
  cross-reference streams, embedded files, CMaps, outlines, and annotations SHALL
  NOT become indexed page text. When a stream's direct `/Length` ends at its
  `endstream` keyword, the stream data SHALL end there, so stream bytes cannot
  add or replace objects.
* Objects stored in object streams SHALL be unpacked within the document budget
  before page, font, and title lookup. Nested object streams SHALL NOT be
  unpacked.
* A PDF protected by the Standard security handler, revisions 2 through 6 with
  RC4 or AES, SHALL be read only when the empty user password opens it and its
  permissions allow text extraction. Any other encrypted PDF SHALL be reported as
  unreadable; no password guessing or bypass SHALL be attempted.
* Text SHALL be read only from show operators inside `BT` ... `ET` blocks, with
  operators recognized as whole content-stream tokens. Font names SHALL resolve
  through the resources of the page or form being read. Spaces and line breaks
  SHALL follow the text position derived from the text and graphics matrices,
  font size, spacing, scaling, and glyph widths.
* For each simple PDF font code, an embedded `/ToUnicode` mapping SHALL take
  precedence. When that code has no usable mapping, the crawler MAY use a bounded
  single-byte decoder that resolves `/Encoding` as a predefined name or an inline
  or indirect dictionary, initializes a private table from a supported
  `/BaseEncoding`, applies `/Differences` within the 256-code space, and derives
  Unicode text from standard glyph-name semantics.
* The simple-font decoder SHALL share the PDF object's reference, cycle, decoded
  byte, and output-text limits. Malformed arrays, invalid scalar names, unknown
  glyph names, unresolved references, and exhausted budgets SHALL leave affected
  codes unmapped. A selected font without a trusted mapping SHALL NOT fall back to
  raw character-code, Latin-1, or heuristic ligature text.
* Extracted text SHALL be valid UTF-8. Latin ligatures U+FB00 through U+FB06
  SHALL be written as their component letters; control characters other than tab
  and line feed, bidirectional formatting marks, and noncharacters SHALL be
  removed. A document SHALL count as readable only with at least eight letters in
  any script.
* The PDF title SHALL come only from `/Title` in the document information
  dictionary named by the newest trailer or cross-reference stream, limited to
  4 KiB of UTF-8. Without that dictionary or its `/Title`, the PDF title SHALL be
  empty.
* CMap, font-encoding, object-stream, and page/Form stream decoding SHALL share a
  32 MiB per-document work budget, and extracted UTF-8 text SHALL stop at 1 MiB.
  Stream decoding and text reading SHALL stop on the reading goroutine when the
  caller's deadline passes: at the fetch-on-extract timeout, at the peer snippet
  rescue budget, and after 5 seconds in the crawler. A stopped read SHALL be
  reported apart from an unreadable document and SHALL yield no text. Archive
  containers SHALL dispatch no new entry after 5 seconds. Existing documents
  SHALL refresh through the normal recrawl lifecycle; repository regressions SHALL use synthetic fixtures, external PDFs MAY be used
  for verification only, and extraction SHALL NOT perform OCR.
* The node SHALL support a full-text search backend abstraction with indexing, deletion, search, and stats operations.
* The node SHALL use an embedded pure-Go Bleve full-text backend, tuned for web search, behind that abstraction.
* The embedded pure-Go full-text fallback, when selected, SHALL persist its own
  index under the configured node data directory.
* The embedded pure-Go full-text fallback SHALL rebuild from the document store
  only when its own persistent index is missing or unusable. A destructive
  rebuild SHALL persist an in-progress marker before retiring index data, clear
  it only after a complete document-store scan, and restart the full rebuild
  before serving if a prior attempt was interrupted. Rebuild writes SHALL use
  bounded 16-document shard batches.
* Before opening an existing full-text index, the Bleve backend SHALL require
  evidence that its segments were written by the current corrected zapx
  generation. The exact immediately preceding corrected generation MAY advance
  its marker before Scorch opens and continue without a rebuild when the new
  reader has passed the logical compatibility gate; a failed transition SHALL
  refuse startup. Missing, malformed, or other stale evidence SHALL persist the
  ordinary rebuild marker before Scorch opens, rebuild from the authoritative
  document store, persist the current generation only after the complete
  rebuild, and clear the rebuild marker last. An already-present rebuild marker
  SHALL satisfy the persist step without being opened, truncated, or rewritten.
  Startup SHALL refuse an old index when no rebuild source exists. A new or
  current-generation index SHALL remain unchanged.
* A stored-candidate search SHALL validate its bounded Bleve hit set through one
  ordered document-vault snapshot when the document directory supports set
  presence. The result SHALL remain aligned with every requested URL, including
  entries after a missing URL. Missing rows SHALL remain orphan candidates;
  requests a stored projection cannot answer SHALL retain the lazy full-document
  path. An ordinary disk query SHALL request exactly the visible candidate count
  first. It SHALL issue the established fourfold bounded retry only when that
  first page contains an orphan and Bleve reports an unseen tail. An orphan with
  no tail SHALL NOT trigger a retry. Ordinary non-candidate search SHALL NOT
  hydrate documents beyond a full page when neither facets nor post-filters
  require them. Candidate presence, projection, filtered or faceted search, and
  evidence hydration SHALL be observation-only. A missing stored document SHALL
  be omitted from visible results and total estimates as applicable, and SHALL
  NOT cause a Bleve index, delete, or queued mutation on the request path.
  Explicit document-lineage operations SHALL own ordinary removal. Historical
  or crash-created full-text drift SHALL remain eligible for the explicit
  document-backed full-index rebuild.
* A disk-backed stored-evidence pass SHALL hydrate at most ten visible local
  results through one URL read-lock scope and one logical document-vault
  snapshot when the directory supports document-set reads. Location values and
  the derived ordered or legacy document values SHALL use independently owned
  read-only transactions per touched physical shard. Returned documents SHALL
  remain position-aligned and SHALL be authoritative only when their embedded
  normalized URL exactly matches the requested identity. Missing or corrupt
  rows SHALL be filtered without mutating Bleve; operational failures and
  cancellation SHALL remain failures. A directory without the set capability
  SHALL retain the one-document compatibility path. The Bleve overfetch tail
  SHALL remain unhydrated.
* Receiving a document whose canonical stored fields are unchanged except for
  `FetchedAt` and `IndexedAt` SHALL NOT rewrite its document record. Those two
  timestamps SHALL remain those of the last substantive stored revision.
  Recrawl scheduling SHALL continue recording each successful fetch separately.
  Equality SHALL include all durable fields, not only the body or content hash.
  Disk-backed ingestion SHALL still verify the full-text entry independently: an absent,
  legacy, or different indexed form SHALL be written, and an identical committed
  indexed form SHALL NOT be rewritten. A failed index write SHALL remain
  retryable even when the document record was already committed. Duplicate
  document identities in a batch SHALL retain last-write ordering.
* The node SHALL compare a fetched page with its stored document before it
  writes. When the page is unchanged and the ingest of the stored revision
  completed, the node SHALL record the fetch, complete the observation, and
  acknowledge the delivery without document, full-text, anchor, URL metadata,
  or RWI posting writes. The URL observation record SHALL keep the content
  hash, extraction generation, and fetch time of the stored revision whose
  ingest completed. A changed page, a first fetch, an interrupted earlier
  ingest, a removal, and a batch without a document SHALL receive the full
  ingest. A failed comparison SHALL return the delivery to the queue.
* Each Scorch shard SHALL use one in-memory persister worker with at most 32 MiB
  of segment input per flush, and SHALL cap a merged segment at 100,000
  documents. Merge planning SHALL use a 2 MiB floor segment size, and every
  existing shard SHALL open with the current merge policy instead of its stored
  one. A one-document flush beside a larger eligible segment SHALL NOT rewrite
  that segment; small flush segments beyond the tier budget SHALL still merge.
  Peer results cached after one swarm search SHALL be stored in one document
  write and indexed in one index batch; a result already stored, repeated, or
  without a URL SHALL NOT be written. Before the disk index becomes available, a shard above one root
  file segment per 100,000 live documents SHALL pass the existing
  filesystem-reserve admission and force-merge one shard at a time. Every merge
  SHALL preserve the live document total. A bounded planner stall MAY retain at
  most one segment per 50,000 documents; a larger stalled total SHALL refuse
  startup. A shard already inside the preferred bound SHALL perform no storage
  preflight or merge. The current-source container lifecycle gate SHALL apply an
  exact 4 GiB node memory limit while exercising indexing and independent node
  and crawler restarts.
* After rebuild and segment consolidation, the disk backend SHALL hold one
  referenced Scorch snapshot at a time and sequentially read every nonempty
  active persisted root through one bounded reusable window before lexical
  warm-up and readiness. Before releasing that snapshot, it SHALL require every
  persisted active segment to expose its live mapping, require the file and
  mapping lengths to agree, and access one byte at every operating-system page
  boundary through the mapping. It SHALL keep at most one root file open, check
  startup cancellation between reads and mapping pages, and refuse startup on
  acquisition, open, read, close, cancellation, invalid-reader, unavailable
  mapping, size disagreement, or no-progress failure. It SHALL NOT read inactive
  retained snapshots, pin pages, or modify segment bytes. The resulting pages
  remain reclaimable operating-system cache; deployments claiming a cold-search
  latency budget SHALL leave enough memory for active roots and their page
  tables and SHALL validate CPU and cache capacity on their actual corpus.
* A stop signal during index preparation or outbound RWI recovery SHALL cancel
  startup at the next cancellation check. Cancellation is cooperative. A held
  Bleve shard lock or operating-system read can delay the stop until it returns.
  The node does not promise a bounded stop time. Startup SHALL exit successfully
  when cancellation is the only failure. If storage setup or node assembly fails,
  the node SHALL close the opened search index. A close error of that index or
  of the main storage SHALL remain an error. Other fatal startup failures SHALL
  also remain errors.
* The node SHALL generate snippets from the document store where document text is available.
* The node SHALL support bounded quoted-phrase preference plus ordered and unordered proximity evidence through the local stored-position path.
* The node SHALL expose machine-readable compatibility status for implemented and missing YaCy surfaces.
* The node SHALL allow operators to configure its storage quota.
* Before closing the sharded vault, the node SHALL stop and join every
  storage-using background loop, including both peer-presence workers.
* The serving sharded vault SHALL open with bbolt freelist persistence disabled
  on ordinary write transactions. An authenticated operator checkpoint SHALL
  take exclusive storage quiescence, force transaction synchronization and
  freelist persistence for every shard, commit one empty checkpoint transaction
  per shard, and leave freelist persistence enabled for subsequent writes. It
  SHALL restore the configured deferred-fsync mode before releasing vault
  operations, attempt every shard, and report each checkpoint and fallback-sync
  failure. A successful durable checkpoint SHALL NOT issue a redundant explicit
  sync. A checkpoint request cancelled before quiescence SHALL perform no writes;
  once checkpointing starts it SHALL finish all shards before releasing the
  vault. The operation SHALL keep the node running and resume vault operations
  after completion. A clean close SHALL also take exclusive storage quiescence,
  force transaction synchronization and freelist persistence for each shard,
  commit exactly one empty checkpoint transaction, and close every shard even
  when an earlier checkpoint or close fails. After a checkpoint failure on a
  shard that used deferred fsync, close SHALL attempt one best-effort explicit
  sync and SHALL return every checkpoint, sync, and close failure together. An
  unclean stop before a successful checkpoint SHALL retain bbolt's scan-based
  freelist reconstruction. Top-level node shutdown SHALL wait for active event
  persistence only through its bounded drain and cancellation grace. If the
  writer remains active, shutdown SHALL report an error and skip vault close so
  process exit retains scan-based recovery; it SHALL NOT close over an active
  transaction or hand vault close to a goroutine that can outlive process
  return. Startup SHALL open shards sequentially and emit stable INFO records
  before and after each open with human ordinal, completed and total shards,
  path, byte size, and duration. A configured RWI filter SHALL restore a valid
  saved filter synchronously before serving. A missing or invalid filter SHALL
  install a conservative answer without scanning the RWI bucket. The node SHALL
  durably consume the shard generation before it uses a saved filter. A failed
  generation delete SHALL stop startup. Sidecar removal failure SHALL log WARN
  and SHALL NOT stop startup. The node SHALL reject symbolic links and
  non-regular sidecars. It SHALL check the header format, identity, generation,
  geometry, side set size, and exact file size before it reads the body. It SHALL
  check the checksum while it reads the body. A side set larger in bytes than
  its fingerprint array SHALL cause a rebuild.
  One owned worker SHALL build one shard at a time after open through bbolt
  snapshots of at most 4,096 records. It SHALL yield at page boundaries to
  interactive reads and admitted writes. It SHALL retain concurrent term writes
  in the side set and publish only under the engine's exclusive gate. Split and
  compaction SHALL schedule this maintenance rather than scan synchronously.
  Cancellation, collection failure, construction failure, and close SHALL leave
  the conservative answer in place. Close SHALL cancel and join the worker before
  it checkpoints all shards. Only a successful generation checkpoint permits a
  filter save. The node SHALL check the side set size limit before the
  checkpoint. It SHALL NOT stamp or save a filter that exceeds the limit, and it
  SHALL log WARN.
  Worker start and successful completion SHALL use INFO. Failure SHALL use WARN
  and include the degraded-shard total.
* Every serving-vault bbolt root SHALL contain buckets only. Each application
  update SHALL validate that invariant before committing. Startup, shard split,
  and compaction SHALL atomically move any ordinary root values into a flat
  durable quarantine before maintenance reads the structural tree. A row MAY
  leave quarantine only when its key is exactly a word hash followed by a URL
  hash, its stored value decodes as an RWI posting, and the posting URL hash
  equals the key suffix. Recovery SHALL commit the original stored bytes to the
  currently routed `rwi` bucket before deleting quarantine evidence, SHALL NOT
  overwrite a different live value, SHALL change collection length only for a
  missing insertion, and SHALL converge after interruption at either commit.
  A replay that inserts no row SHALL commit no destination shard change.
  Invalid and malformed evidence SHALL remain verbatim in quarantine.
  Recovery SHALL move each conflicting row verbatim, in one transaction on its
  quarantine shard, to a separate conflict bucket. Recovery SHALL NOT replay a
  row from the conflict bucket, so a later deletion of the live row stays in
  effect. Split, compaction, commit, and retained legacy migration SHALL
  return an error for an unresolved structural-root record rather than panic.
  Any intervention SHALL emit one stable WARN record carrying isolated,
  restored, already-present, conflict, and retained totals. The conflict total
  SHALL count only the rows moved in that pass.
* Concurrent storage-capacity preflights SHALL share one successful live-byte observation for at most one second and SHALL compare it with the current quota on every call. Exact usage reads SHALL remain exact and SHALL refresh the shared observation. A newer exact observation SHALL supersede an older in-flight preflight. One non-context measurement failure SHALL be returned to its leader and every current waiter but SHALL NOT be cached for a later caller wave. A cancellation or deadline from the measurement leader SHALL allow a healthy waiter to open one replacement measurement; a cancelled waiter SHALL return promptly. The preflight is advisory; commit-time operating-system capacity failures SHALL remain final backpressure.
* A sharded-vault collection length SHALL remain exact without making every
  mutation write one shared counter shard. The retained legacy length SHALL be
  the immutable upgrade base; each new insertion or removal SHALL commit its
  monotonic length change on the record's physical shard. `Len` SHALL aggregate
  that base and every current shard's additions and removals. Length-change rows
  SHALL remain pinned during a linear-hash split, and the result SHALL remain
  exact across restart and partial multi-shard retry. Opening a vault after such
  writes with an older binary is an unsupported downgrade; rollback requires a
  coordinated pre-upgrade backup.
* A sharded-vault write whose stored bytes already equal the new stored form
  SHALL NOT rewrite the record. Any difference, including a stored value that
  fails its integrity check, SHALL be written.
* An ordinary sharded-vault update SHALL NOT commit a physical shard that it
  read without changing. Mixed updates SHALL commit their changed shards only,
  concurrently, attempt every changed shard and await every attempt. When
  several shard commits fail, the update SHALL report the failure of the
  lowest-numbered shard. Successful shard commits SHALL NOT be rolled back when
  another shard fails; one update SHALL NOT imply cross-shard atomicity.
  Read-modify-write operations SHALL retain their existing writer exclusion and
  structural validation. Failed transactions SHALL release their locks, and
  callers SHALL preserve retry evidence until its dependent state has committed.
  Explicit clean-shutdown checkpoints SHALL still commit every shard.
* The main-vault quota SHALL remain a soft admission and eviction target for
  logical live rows. It SHALL NOT be described as a filesystem or aggregate data
  limit and SHALL exclude Bleve, node and crawler checkpoint databases, allocated
  free pages, open-but-deleted blocks, and temporary storage-engine copies.
* The node and crawler SHALL expose independent reserved-free and recovery-
  hysteresis bootstrap values with matching live Admin settings. Each process
  SHALL measure the filesystem containing its own data directory, SHALL fail
  gate-managed growth admission closed when measurement is unavailable, and
  SHALL resume only after available space reaches the reserve plus hysteresis.
  Removal, eviction, settlement, and recovery paths SHALL remain available where
  startup has otherwise completed.
* Node compaction and shard splitting SHALL serialize actual-source headroom
  measurement, a forced fresh filesystem observation, admission, and the
  complete copy. Retained legacy-state migration SHALL admit each bounded page
  with payload and allocation headroom. The policy is advisory; a hard aggregate
  maximum requires an operator-provisioned filesystem/project quota or a quota-
  capable volume for each data placement.
* The node SHALL expose operator controls for network, crawl, index, search, and security settings.
* The admin Network page SHALL obtain the complete known peer roster and render
  exactly 20 peers per page while preserving server-side sorting and no-JavaScript
  navigation. A roster of 270 peers SHALL therefore expose 14 pages.
* The admin Network page SHALL expose an explicit CSRF-protected public-endpoint
  reachability action. Its result SHALL use any current external peer
  classification, including an all-`junior` unreachable result, without a direct
  override. Only when no current peer observation exists MAY it execute one fresh
  bounded direct query, and only against an explicitly configured public
  self-test URL. It SHALL otherwise report the state as unconfirmed. The result
  SHALL include its evidence source and observation time when known and SHALL be
  recorded as an operator event.
* The admin Crawler monitor SHALL render the unified all-profile run snapshot in
  pages of exactly 20 rows, while totals and health remain based on the complete
  snapshot. Its selected page SHALL survive periodic refreshes and run controls.
* The admin Crawler monitor SHALL render a textual Connected or Disconnected
  crawler-fleet state from the current typed runtime snapshot on every monitor
  refresh. It SHALL show the connected crawler count and SHALL state that queued
  orders remain pending when no crawler is connected. Color SHALL NOT be the
  only carrier of the connection state.
* The admin Crawler page SHALL submit focused URL and topic demand without storing
  named crawl profiles or creating crawl-order dispatches. The crawler SHALL apply
  its current runtime policy when demand enters its persistent frontier.
* The admin Crawler monitor SHALL link every retained run to a detail view that
  displays its separate whole-run and per-host maxima plus its bounded recent URL
  outcomes. Both views SHALL keep wide tables inside an explicitly focusable
  horizontal-scroll region.
* The admin Activity page SHALL render retained searches newest-first in pages of
  exactly 20 rows while lifetime totals and top-word summaries remain based on
  the complete retained activity snapshot.
* Every stylesheet and script referenced by an Admin template SHALL carry a
  revision derived from its embedded content so an upgraded binary cannot reuse
  a fresh cached representation from an earlier release.
* The node SHALL expose stable typed admin APIs for the administration UI.
* The node SHALL expose readiness as a machine-readable operations endpoint
  separate from lightweight health/liveness.
* The node SHALL expose local search index availability, backend, document count,
  and update time through a stable typed admin API.
* The admin Index page SHALL schedule a full disk-index rebuild durably for the
  next node restart without deleting or replacing the active index in the request.
  The action SHALL be idempotent and SHALL expose pending or unavailable status.
* The admin Index storage/status table SHALL report the node filesystem reserve
  state and, while crawlers are connected, their aggregate storage-reserve state.
  The System Monitor shelf SHALL NOT duplicate either reserve row.
* The admin Index document browser SHALL link to an escaped detail view backed by
  one exact document-store lookup. The view SHALL bound extracted content to 32
  KiB and each stored collection to 50 entries while reporting full stored totals
  and the document's stored and current extraction generations.
* Index administration SHALL NOT use a node crawl dispatcher for extraction refresh
  or migration work. Any future recrawl action SHALL submit crawler demand through
  the same authenticated data-exchange boundary used by focused URL seeds.
* Overview and Index SHALL use the local full-text backend's document count as
  the authoritative local index population. Overview SHALL report YaCy URL
  metadata records as a separately labelled population.
* Overview SHALL refresh one process-memory snapshot at the existing metrics
  interval. On Linux it SHALL report `VmRSS`, `RssAnon`, `RssFile`, and
  `RssShmem` from `/proc/self/status` as resident set, anonymous, file-backed,
  and shared-memory RSS. It SHALL report Go heap object bytes separately as a
  runtime allocation measure and SHALL NOT present that value as an additional
  RSS component. A missing, malformed, or overflowing individual observation
  SHALL render as unavailable without hiding the remaining observations.
* The admin UI SHALL use IBM Carbon and SHALL be comparable by category to original YaCy administration without copying the legacy servlet UI.
* Native `yago-v2` P2P, if added, SHALL be optional and SHALL NOT change legacy `/yacy/*` compatibility behavior.

## Non-Functional Requirements

* The node SHALL durably retain accepted records before acknowledging them.
* The node SHALL apply backpressure when it cannot durably retain further accepted records.
* The node SHALL keep memory usage bounded independently of total stored RWI size.
* The node SHALL keep memory usage bounded independently of total document store
  and full-text index size.
* The node SHALL set explicit limits on all caches, queues, buffers, batches, and request bodies.
* Unauthenticated administrator login and setup bodies SHALL be limited to 16 KiB and admitted through one 32-slot process-wide predecode gate shared by JSON and HTML forms. JSON login and setup SHALL require the `application/json` media type. The first-run HTML setup GET SHALL issue a short-lived unpredictable signed token in a host-only `HttpOnly`, `SameSite=Strict` cookie and the rendered hidden field; its POST SHALL validate both copies and the signature and expiry before creating credentials, then clear the cookie. Usernames SHALL be limited to 256 bytes, passwords to 1 KiB, tracked login identities and failures SHALL be bounded, and at most two Argon2 operations SHALL run process-wide.
* Dynamic authentication and administrator HTML SHALL be `private, no-store`. Authentication pages SHALL permit only same-origin static styles and images, SHALL reject framing, and SHALL disable all other content sources. The login page SHALL leave the account name empty and SHALL expose only bounded node name, advertised swarm endpoint, processor model and logical processor count with architecture fallback, total/free memory, configured data-filesystem free space, version, and uptime values; an unavailable individual value SHALL NOT prevent the remaining values from rendering. The authentication stylesheet's exact current content revision MAY be cached as immutable, its canonical unversioned path SHALL revalidate, and every wrong, duplicate, extra, encoded, malformed, or noncanonical revision request SHALL return a no-store `404`.
* The local index-result cache SHALL retain at most 256 entries and 16 MiB in byte-aware LRU order, deep-clone retained payloads, release stale generations immediately after an index, batch, or delete call that attempted a write, including a failed attempt, keep its entries after a call that attempted no write, share one index search among identical concurrent misses of one generation, and serve but not retain an entry that exceeds the budget by itself.
* The node SHALL complete requests within bounded deadlines.
* The node SHALL prefer availability and data integrity over ingestion throughput.
* The node SHALL support low-resource Linux-class devices, including Raspberry-Pi-class hardware.
* The node SHALL preserve compatibility with standard YaCy peer-to-peer contracts.
* The node SHALL NOT require rebuilding the complete index in memory after restart.
* The node SHALL NOT corrupt persistent state when disk is exhausted.
* Storage engines SHALL be replaceable behind a narrow interface.
* Search backends SHALL be replaceable behind a narrow interface.
* Document storage SHALL enforce size limits, retention policy, and security policy before raw content or raw-content references are stored.
* Operational behavior SHALL be observable through machine-readable metrics.
* Security-sensitive behavior SHALL default closed until configured by an operator.
* The crawler SHALL deny private, loopback, link-local, multicast, unspecified, and metadata destinations by default.
* The crawler SHALL protect against DNS rebinding by validating destinations at admission and fetch time.
* The crawler SHALL expand explicit XML sitemap URL sets, sitemap indexes, and
  plain text sitelists into bounded normal URL crawl requests before frontier
  admission. Link and sitemap discoveries SHALL remain within the effective
  crawl-profile depth ceiling.
* The crawler SHALL run as an independent worker with one persistent URL frontier.
  It SHALL select URLs, maintain retry and recrawl state, fetch pages, enforce
  robots policy and host politeness, expand admitted links and sitemaps, and decide
  when a URL is no longer eligible. The node SHALL provide demand signals and
  accept document mutations; it SHALL NOT fetch targets, assign URLs, own retry
  state, write recrawl times, or dispatch crawl orders.
* Search exposure, clicks, and focused URL submissions SHALL be stored as bounded,
  aggregate topic and canonical-URL demand. Focused seed batches SHALL validate
  every URL before one atomic write. The crawler SHALL read changed demand pages
  with a persistent cursor, rank eligible records using recency and engagement,
  and retain no browser or account identity. Demand SHALL decay with a 30-day
  half-life; records without activity during the prior 150 days SHALL NOT start
  new work.
* The crawler SHALL persist queued, fetching, fetched, indexed, failed, deferred,
  blocked, and cancelled page states. A process restart SHALL recover unfinished
  work without fetching a committed page twice. Temporary fetch failures SHALL
  retain the URL with bounded retry attempts and backoff. A demanded URL MAY be
  revisited after the crawler-owned recrawl interval. The node SHALL NOT keep a
  second recrawl frontier or a recurring crawl schedule.
* Every page attempt SHALL have a five-second wall-clock deadline covering robots
  evaluation, host admission, fetch, and parsing. Expiration
  SHALL settle or defer the URL and release the page worker so other eligible URLs
  can proceed. Robots network reads SHALL have a two-second deadline after host
  admission. Requests to the same origin SHALL share one robots load.
* While a page attempt is active, its hostname SHALL be excluded from other page-
  worker frontier claims. Excluded URLs SHALL remain in their existing frontier
  state and SHALL NOT consume the ready-claim scan budget. The released host MAY
  be claimed again when its politeness schedule permits; the global fetch-worker
  limit SHALL bound concurrent hosts and attempts.
* The crawler SHALL emit each fetched document mutation to a durable local outbox
  before network transmission. It SHALL send bounded asynchronous, idempotent
  document upserts and URL removals over the authenticated
  `CrawlerDataExchange`. The node SHALL acknowledge a mutation only after the
  document store, full-text index, URL metadata, and RWI postings have been
  updated. A lost acknowledgment SHALL leave the mutation available for retry.
  Permanent HTTP 404 and 410 results SHALL remove stale indexed documents.
* Each crawler heartbeat SHALL report worker identity, active fetch count, current
  URL and stage, and a bounded sample of waiting URLs with wait reason and
  eligibility time. The crawler SHALL report cumulative fetched, indexed, failed,
  robots-denied, duplicate, and pending totals at five-second intervals. The node
  SHALL derive pages-per-minute values from these crawler reports. Reports older
  than three heartbeat intervals SHALL be marked stale and SHALL NOT contribute to
  live pending totals. No node order-queue value SHALL be presented as crawler
  throughput or frontier depth.
* During active frontier processing, the crawler SHALL write one structured
  progress log record per minute. The record SHALL distinguish completed page
  fetch and index rates from HTTP request starts, robots requests, response
  status classes, host-admission wait, request duration, mutation sends and
  acknowledgments, frontier state, and pending outbox size. It MAY include a
  bounded summary of busy hostnames and SHALL report when host summaries are
  omitted. Slow-stage and failure logs SHALL identify pages by persistent page
  ID, hostname, and stage; routine stage starts SHALL NOT emit a log line per
  page. Ordinary logs SHALL NOT include full URL paths, query text, page content,
  or credentials.
* Admin Crawler SHALL accept focused seed URLs and a topic. A successful submission
  SHALL create aggregate focused-demand records; it SHALL NOT create a node-side
  task or promise a completion time. Admin Crawler and Crawler pulse SHALL display
  the crawler-reported pending total, current and waiting URLs, active workers,
  and per-minute fetched and indexed rates.
* The crawler SHALL reject unsupported schemes, credentials, private or local
  destinations, and DNS answers outside the configured network policy. It SHALL
  revalidate destinations when fetching and after redirects, enforce response
  size and redirect limits, and apply the node's canonical denylist before
  frontier admission and fetch.
* The old `CrawlOrder`, order lease, and order settlement messages MAY remain in
  the protobuf schema for compatibility. The current node SHALL NOT open or
  schedule work through the legacy order broker, and the current crawler SHALL
  NOT consume its order stream. Heartbeat, runtime-policy, and progress messages
  MAY remain on the existing control RPC while the data exchange evolves.

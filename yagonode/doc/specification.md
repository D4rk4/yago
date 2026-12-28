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
  - HTTP fast fetch path
  - optional browser slow fetch path
  - robots.txt, sitemap, canonicalization, politeness
  - content extraction and deduplication
  - emits DocumentIngest + RWI postings + URL metadata
```

Each crawler-generated RWI posting carries field `n` (the URL component count)
once per page. The crawler splits the URL on the delimiter set
` /()-:_.,?!'"` plus space, after stripping the scheme prefix through `//`
only when its position is greater than zero, lowercases the remaining string,
keeps interior empty components, drops trailing empties, and stores the count
as a one-byte cardinal that wraps to its low byte. Other generated fields keep
their existing saturation widths. The Java revision and the synthetic counting
inputs are recorded in
`yagonode/test/fixtures/yacywire/component-count-provenance.md`.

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
* A local full-text `site:` constraint SHALL admit only the exact normalized host and its counterpart with one leading `www.` label. No other host, including arbitrary subdomains and suffix-confusion hosts, SHALL be admitted. A negative `site:` constraint SHALL exclude the host family and normalize the bare and `www.` forms equivalently. Each host, domain, and suffix constraint SHALL treat the Unicode and ASCII spellings of an international host name as one name. It SHALL treat all spellings of one IPv6 address as one host. A request containing only operators SHALL remain keyword-seeded and SHALL NOT trigger a full-corpus match-all scan.
* Public search SHALL use straight single or double quotes to delimit phrases. Typographic quotes SHALL separate ordinary words. A positive single-quoted group with one word SHALL remain ordinary. Other closed positive phrases SHALL require their ordered words in one field value. Punctuation between adjacent words MAY differ. A closed negative phrase SHALL exclude the complete phrase, not its individual words. An unclosed positive quote SHALL NOT create a required phrase. An unclosed negative quote SHALL exclude its remaining ordinary words. A negative joined word SHALL exclude its adjacent words, not each word separately. An exact-shape literal SHALL use exact matching. Outbound web queries SHALL preserve negative joined tokens. Negative `inurl:`, `tld:`, `filetype:`, `language:`, and `author:` modifiers SHALL exclude matching values. Unknown language SHALL remain eligible. `-near` SHALL exclude the ordinary word `near`. `-/date` SHALL be ignored.
* Public search SHALL preserve significant short-word and joined-token conditions during local retrieval and recovery. A sole one-character word SHALL remain searchable. A lowercase one-character word inside a longer query MAY remain optional and SHALL NOT add a ranking signal. Peer and web evidence SHALL satisfy positive text conditions in visible text or, for eligible peer rows, fetched page text. A visible negative text condition SHALL exclude the row. A retained row with unchecked body text SHALL NOT claim absence of the negative condition.
* Existing indexes SHALL support these conditions without a blocking rebuild. Disk retrieval SHALL verify stored candidate text in bounded rank order. Without an exact total or facets, it MAY stop when the row window is full and report a lower-bound total. The lower bound SHALL count returned rows. Totals SHALL count matching documents before duplicate consolidation. A full portal or YaCy HTML page with a lower-bound total SHALL offer the next page. With a caller deadline, the text-condition scan budget SHALL be the smaller of five seconds and three quarters of the remaining time. Without a caller deadline, the budget SHALL be five seconds. A budget end SHALL retain confirmed rows. It SHALL report partial coverage only when the returned row window is not full. An empty conditional window that remains open SHALL NOT prove that no matches exist. A stop-word-only phrase MAY require a full-scope scan. Current stored text SHALL replace the text of an accepted row only when the stored page satisfies the query conditions. YaCy public search SHALL label a lower-bound total with `X-Yago-Total-Relation: lower-bound` without changing the JSON or RSS body shape.
* Filter postings SHALL select candidates for site, domain, language, file type, publication date, first-seen date, and content class. Stored-document checks SHALL remain authoritative. An incomplete shard SHALL retain its unversioned documents as residual candidates. A paced background upgrade SHALL add postings without blocking search. A restart SHALL resume the upgrade. Unreadable or unpreparable documents SHALL remain unversioned and be counted in a warning.
* Disk retrieval SHALL first request 256 hits in score order, with document ID as the tie breaker. It MAY make one larger request in the same order. When the first raw total is at most 100,000, the second request SHALL ask for 100,000 hits. When the first raw total is greater, it SHALL ask for 16,384 hits. The second examination SHALL use new rows, totals, facets, and orphan records. It SHALL NOT combine its hit list with the first list. A complete examination of every hit in one request SHALL give an exact total and facets. A facet dimension with more than 16,384 labels SHALL be omitted. An incomplete examination SHALL give a lower-bound total without facets. It SHALL be partial only when the returned row window is not full. If the second examination ends early, the longer row list SHALL be retained, with the second selected on a tie. If the second request reaches its budget before it returns hits, the first row list SHALL be retained. A failed shard SHALL return an error. A hit list with fewer hits than the smaller of the request size and raw total SHALL return an error. Each request SHALL read one snapshot per shard. The shard snapshots and document store SHALL NOT be described as one global atomic snapshot.
* Each disk index SHALL admit at most two larger second requests through the end of their hit-list examinations. Admission SHALL wait within the existing scan budget. A budget end during admission SHALL retain the first row list as a lower bound. Caller cancellation SHALL return an error. Requests that cannot use a stored candidate projection SHALL NOT request that field. They SHALL retain the analyzer field. In synthetic 50,000-hit phrase and 50,004-hit facet tests, one request had sampled peak heap increases of 141 MB and 162 MB, respectively. These synthetic values are not memory limits.
* The node SHALL support federated search across local and DHT-selected reachable peer results. Remote targets SHALL pass advertised RWI-inventory gates, balance redundant candidates randomly within each vertical partition, and retain partition coverage before redundancy. With the default exponent 4 and an eligible candidate in every partition, a one-word request SHALL query all 16 vertical partitions within the fixed 32-attempt budget. The swarm searcher SHALL select content words from the parsed query. When a longer word exists, it SHALL omit one-character words from peer requests. If no content word remains, it SHALL select the eligible longer words, or all words when none are longer. Word hashes and negotiated evidence requirements SHALL use the same selected words. Evidence ordinals SHALL refer to the original word positions. Every multiword primary request SHALL carry stock YaCy `abstracts=auto`, and exact secondary recovery SHALL consume only the index abstracts returned by those primary requests without separate per-term abstract probes. When swarm morphology is enabled, a multiword query SHALL retain one exact conjunctive primary request. Its bounded abstract recovery MAY address corpus-observed forms and regular forms verified by supported Snowball-rule analyzers, SHALL union forms within each selected query requirement and SHALL intersect across all selected requirements. It SHALL preserve the original query for evidence and ranking. It SHALL retain at most 12 forms per requirement, 20 forms across the request, and two peers per form. Candidate generation SHALL NOT claim to identify a single query language. It SHALL retain every applicable rule-backed analyzer identity even when its stem is unchanged or equal to another analyzer's stem, SHALL round-robin proposals across those identities under a 2,048-attempt cap, and SHALL retain a proposal only when its proposing analyzer maps it back to that analyzer's query stem. Duplicate surfaces SHALL collect their distinct verifying analyzer identities. One global order SHALL prefer distinct-analyzer agreement, shorter edit distance and length difference, greater retained prefix and rule support, analyzer priority, and lexical order; the original form SHALL remain first and the result SHALL contain no more than 12 surfaces in total. Rule-based generation SHALL accept only terms from four through 32 Unicode runes and SHALL return only the normalized base form outside that range. The second round SHALL run only for a multiword query whose first round returned fewer than 10 unique rows. It SHALL exclude first-round URLs before it limits the selected URLs. After intersection, each peer SHALL receive at most one stock-compatible secondary metadata request. That request SHALL carry the union of term hashes and selected URL hashes that the peer proved through its own abstracts, matching Java YaCy's `SecondarySearchSuperviser` rather than a Yago-only extension. Primary, abstract, and metadata work SHALL share the existing aggregate remote deadline, actual-attempt ceiling, and response, metadata-row, and abstract-entry budgets. A resource-producing request to a cooperating Yago peer MAY additionally use its negotiated wire requirements, whose hash multiset SHALL match that exact primary wire request, for one strict analyzer-backed candidate search inside the same peer request. A requester MAY map a validated single-word variant ordinal back to its original ranking requirement only through its own one-to-one morphology plan; a peer SHALL NOT supply remapping data. That search SHALL retain at most 32 candidates, SHALL stop after 100 milliseconds, SHALL preserve every wire requirement, and SHALL NOT add a variant request or network round. Stock YaCy peers SHALL retain exact RWI behavior. The rule-derived supplement can address common regular siblings absent from the requester's corpus, but a suppletive or analyzer-unconnected form remains undiscoverable unless it was observed or a cooperating peer supplies analyzer recall.
* The first-round swarm cache SHALL be memory-only. An entry SHALL expire five minutes after the first round ends. The cache SHALL retain at most 64 entries with a 16 MiB accounting limit. The accounting SHALL include row properties, match evidence, peer seeds, and pending URLs. A second-round answer SHALL change only the cached round that asked for it. A round SHALL be cached only if at least one peer returned a row and the round was not canceled. It SHALL retain peer rows, peer failures, and incomplete second-round requests, but SHALL NOT retain index-abstract word lists. A hit SHALL skip the first round and send only incomplete second-round requests. A hit SHALL NOT change peer reputation. The denylist, safe search, evidence filter, and ranking SHALL run after the cache on each request. The admin search explanation SHALL NOT use the cache. The fan-out log SHALL include `firstRoundCached`.
* Exact local retrieval SHALL build a required-term conjunction for each candidate language analyzer and exempt a word only inside a branch whose analyzer folds it away; every analyzer-position component group of one source term SHALL remain required. Latin-script queries SHALL reach every registered Latin-language analyzer. Ambiguous function words SHALL be verified against the stored document analyzer before admission. Chinese, Japanese, and Korean branches SHALL index mandatory source-offset-preserving character unigrams and overlapping bigrams, so a one-character query and a shorter sequence inside a longer unsegmented run remain searchable. Chinese and Japanese document analyzers MAY add optional dictionary segments as ranking evidence, and Chinese indexing/querying MAY canonicalize only mappings that preserve the original code-point count and byte-span correspondence. Query recall SHALL NOT depend on optional dictionary segments. Pseudo-relevance terms SHALL only reorder exact matches. Fuzzy recovery SHALL run only after a true miss, use the same analyzer-specific conjunction rule, require every retained parsed term through bounded analyzer-consistent edit distance with a shared-prefix floor, disable fuzzy matching for tokens above 64 Unicode runes, and SHALL NOT use document-wide character-gram conjunctions. Distance-two recovery SHALL preserve the first four Unicode runes. Every disk query SHALL inspect its request context immediately before and immediately after term-reader construction, `Next`, `Advance`, and supported Scorch optimization boundaries; SHALL perform no later term-reader operation after cancellation; SHALL close a reader returned after cancellation; and SHALL preserve query validation, honest exhaustion, failures, and supported term-reader optimization. Disk fuzzy query construction SHALL additionally inspect its request context immediately before and immediately after every field-dictionary step, SHALL enumerate no later entry after cancellation, and SHALL preserve every fuzzy-automaton and BM25 reader capability the underlying reader provides without inventing an unsupported capability. In-memory queries SHALL remain unchanged. Local snippets SHALL use a bounded stored-document evidence scan over matched literal, morphological, or bounded fuzzy surfaces and, when the evidence carries term positions, SHALL show the window of at most 320 runes inside one field value that covers the most distinct query requirements, preferring the shorter span and then the earlier offset; a heading-only or trusted-anchor-only match SHALL render evidence from that field. The excerpt SHALL then start and end at a sentence or paragraph boundary, a Unicode sentence terminal followed by whitespace or a line break, without cutting the selected matches, and SHALL keep the bounded window when no such boundary exists. Human search surfaces SHALL mark validated query-match offsets obtained by applying that result's indexed language analyzer to its bounded final snippet. A hydrated local result SHALL retain at most 128 absolute stored-body query spans from the same evidence pass. A local result with body evidence SHALL link the public cached-copy surface to `GET /cached` with exactly one `u`, `analyzer`, `start`, and `end` value and one to 32 repeated `terms` values. The analyzer SHALL contain at most 64 lowercase ASCII letters, digits, underscores, or hyphens; each term SHALL contain at most 256 UTF-8 bytes and all terms at most 4 KiB; `start` and `end` SHALL be decimal byte-offset anchors with `0 <= start < end <= 2^30` and an at-most-8-KiB requested range. The stored anchor SHALL exist and preserve UTF-8 boundaries. The cached passage SHALL expand it by at most 256 source runes on each available side without crossing the 2,048-rune result cap, then return at most 128 analyzer spans relative to the expanded passage. Invalid passage parameters, analyzer identities, or stored ranges SHALL return HTTP 400; an absent passage source or document SHALL return HTTP 404; a backend failure SHALL return HTTP 500. A request carrying only `u` SHALL retain the ordinary full cached-copy behavior. Before lexical ranking, up to the first 500 peer, web, and legacy-RWI candidates without authoritative evidence SHALL analyze only their bounded visible title, snippet, and decoded URL in memory while the request context remains live. A compatible row language hint SHALL select its registered analyzer; a conflicting, absent, or unregistered hint SHALL use script routing, and a script without a registered candidate SHALL use the Unicode-normalizing standard analyzer. Position keys SHALL preserve at most 32 raw query requirements, each field SHALL retain at most 64 positions per requirement, and the snippet SHALL retain at most 128 validated byte spans. Analyzer evidence is authoritative even when it contains no span. Invalid or empty visible text, unavailable analyzer infrastructure, and rows not completed before cancellation or deadline SHALL retain bounded Unicode word-form matching, boundary-aware literal identifiers, and intra-token matching for scripts that do not conventionally delimit every word with whitespace.
* Ordinary requested-hit retrieval over an analyzer-scoped disk index SHALL execute one native Bleve alias query. Within every child `IndexReader`, a private candidate searcher SHALL enumerate the unscored disjunction of complete analyzer-specific lexical requirement branches. A strict or fuzzy branch SHALL require every term retained by that analyzer; a relaxed branch SHALL apply the same minimum-term rule as the final query. A branch that folds away every term SHALL be absent. A whole-query analyzer-token signature equivalent to the standard branch MAY share that branch; an unavailable analyzer and every CJK dictionary branch SHALL remain independent. Analyzer scope, exclusions, domain constraints, and optional expansion terms SHALL remain absent from that candidate query. The searcher SHALL inspect at most 4,097 matches per child. A child that exhausts at 4,096 documents or fewer SHALL expose copied and sorted internal identities as a zero-score filter to the unchanged scoped query in that same reader; a complete empty set SHALL become MatchNone. The 4,097th match SHALL become a zero-score MatchAll filter so that the unchanged scoped query remains exhaustive for that child. Internal identities SHALL NOT cross an `IndexReader`, cache, or request boundary. The unchanged scoped query and native alias SHALL remain authoritative for identities, ordering, BM25 scores, field scores, totals, child concurrency, merge, status, errors, and cancellation. An explicit diagnostic explanation SHALL retain the exhaustive scoped query so its explanation tree is unchanged. Cancellation, a missing identity, or candidate construction, iteration, or close failure SHALL NOT become a truncated success.
* Public search SHALL reject queries above 512 Unicode runes or 32 combined required and excluded parsed terms before retrieval. The interactive search pipeline SHALL enforce a 4.5-second end-to-end processing deadline and preserve completed local results when peer work reaches its deadline. One remote fan-out SHALL resolve one immutable self-seed snapshot for all selected peers. YaCy `resource=local` and admin `scope=local` SHALL never use swarm or external web search. Every Tavily search depth SHALL use global local-plus-peer retrieval and SHALL permit web search only according to the effective operator fallback policy. Privacy-permitted `enabled` web search SHALL use an ordered miss cascade: exact/morphological local retrieval with any selected swarm search; one bounded local-exact rescue when that exact stage is incomplete and carries no primary result, or bounded local fuzzy recovery when it completes with an honest miss; then web search if the selected local path also misses. The rescue and fuzzy paths SHALL be mutually exclusive. The `always` mode SHALL start web work alongside local and peer work on every eligible query and SHALL rank-fuse and deduplicate completed primary and web rankings. The eligible exact local-plus-swarm and peer-evidence stage SHALL have a maximum budget of 4,100 milliseconds. Conditional supplementation SHALL decide within 600 milliseconds and MAY start web retrieval beside a pending primary stage. Local-exact rescue SHALL receive at most 150 milliseconds except when exact-stage capacity exhaustion selects a capacity-only budget of at most 500 milliseconds; fuzzy recovery SHALL receive at most 150 milliseconds. The hedged web stage SHALL use the shared 4.5-second deadline with 100 milliseconds reserved for assembly. Conditional supplementation SHALL reserve one second for web work when the caller deadline permits, and bounded local recovery MAY run concurrently. Engine fetch-and-parse work SHALL admit at most eight attempts process-wide. An unavailable engine set SHALL be exposed as a recoverable web partial failure rather than an indistinguishable honest miss. Provider diagnostics SHALL use stable failure categories and SHALL NOT log the submitted query or provider request URL.
* A Tavily-compatible search that retrieves zero rows from its sources, carries at least one lost-source partial failure, and retains a live original caller context SHALL return HTTP 409 with `Retry-After: 1` and the existing detail-only error envelope and `search_unavailable` code. Availability SHALL be decided on the rows the sources returned, never on the rows remaining after the caller's own date, domain, or exact-match filters. A partial failure that describes only the shape of the caller's query, such as a swarm fan-out holding no word hash, SHALL NOT count as a lost source. A recovery stage whose index scan ends at its time limit SHALL report the deadline of that stage. A scan with more matches than its hit limit SHALL count as a lost source, also when its time limit ends it. A scan with a storage error SHALL count as a lost source. After exact retrieval completes, a fuzzy-recovery deadline SHALL NOT count as a lost source on this surface, and neither SHALL an individual failed peer when the remote stage remains within its deadline and at least one peer returned a valid completed answer to every requested query variant; a valid empty peer answer qualifies. A web failure, the loss of every peer, a peer failure without evidence of a valid peer answer, an absence of peer targets, a failure of a required exact or local stage, a remote-stage budget or capacity failure, a fuzzy-recovery failure other than a deadline, and any unrecognized failure SHALL remain lost sources. Every partial failure SHALL remain in search diagnostics, and this tolerance SHALL NOT mark the answer exhaustive, permit caching it as complete, or change YaCy-compatible or portal availability. A deadline in a required child or source while the original caller context remains live SHALL use that retryable availability response. Cancellation or a deadline inherited from the original caller SHALL retain the infrastructure-error path. A complete honest miss SHALL remain HTTP 200 with an empty result list, a request whose own filters retained no retrieved row SHALL return HTTP 200 with an empty result list, and a row-bearing partial response SHALL remain HTTP 200. HTTP 503 on this surface SHALL be reserved for capacity and admission refusals.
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
* The served-result denylist SHALL load its immutable snapshot at startup and SHALL publish a changed snapshot after a successful mutation or a durable reconciliation. An add whose durable state cannot be read SHALL fail closed by including the requested entry; an indeterminate remove SHALL retain the prior policy. Request-time filtering SHALL NOT scan persistent storage or iterate every configured domain for each result. A changed snapshot SHALL end all earlier search windows. The next page request SHALL run the search again with the current rules. A response SHALL NOT contain a row that these rules block. A response that loses a row to a rule SHALL subtract the row from the total and SHALL omit the facet groups. A blocked page outside the examined rows MAY stay in the total and the facet groups. A domain rule SHALL match the Unicode and ASCII spellings of an international host name, and each spelling of an IPv6 address.
* Canonicalizable exact URL denylist rules SHALL match the shared canonical URL identity in served results and crawl admission. Persisted raw aliases SHALL remain individually removable, and removing one alias SHALL NOT unblock another retained alias. An exact URL rule SHALL match only one spelling of an international host name. Domain suffix rules and literal matching for values outside canonicalization SHALL remain supported. Additions SHALL validate both retained raw rules and the canonical outgoing policy against the shared contract limits within the serialized mutation, before durable or visible state changes. Rejected additions SHALL leave both unchanged. Legacy oversized policies SHALL remain readable and removable without automatic pruning. The receiver SHALL verify the existing wire revision before compiling canonical match indexes.
* Admin Crawler SHALL distinguish pending node orders, leased orders and each run's pending URLs. Clearing pending orders SHALL require an authenticated, CSRF-protected explicit confirmation. After reconciling pending discovery intents, the node SHALL capture one finite deletion boundary, remove only still-pending orders below that boundary in bounded atomic transactions, preserve leases and later arrivals, and report only committed removals alongside any partial failure. Discovery ownership and recovery intents SHALL remain consistent after deletion and reopening; ordinary submission idempotency SHALL remain intact. Indexed documents, schedules and settings SHALL remain unchanged. Per-run cancellation SHALL remain the separate control for a worker's pending URLs.
* Admin Crawler SHALL let the operator edit the seed URLs, scope, depth, and interval of a recurring crawl schedule. An edit SHALL keep the schedule name, state, and last dispatch time. An edit with no seed URLs or an interval below one hour SHALL change nothing. Run now SHALL dispatch the schedule through the crawl-start path, also when the schedule is paused. A successful Run now SHALL record the dispatch time, so the next automatic dispatch waits one full interval. A refused Run now SHALL show the error and SHALL keep the last dispatch time.
* The Admin Index document browser SHALL apply a one-second budget to scan admission and cooperative document scanning.
  An earlier request deadline SHALL take precedence.
  A timeout or scan failure SHALL preserve collected rows and mark the list unavailable or partial.
  A successful empty scan SHALL NOT be marked as a failure.
  An empty sampled list SHALL distinguish the scanned sample from the complete document collection.
  This budget SHALL NOT imply a deadline for other Index sections or storage operations that do not observe cancellation.
* A stored-document visitor stop SHALL stop traversal across all document partitions.
  Complete traversal SHALL continue to include both legacy and ordered documents.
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
* Optional crawl seeding from web-fallback results SHALL run outside the search response path through two process-wide workers, admit at most 128 pending jobs, and give each admitted job a fresh background context that expires ten seconds after execution begins. A full pending queue SHALL warn and skip only the new optional job. URLs SHALL be normalized before admission, SHALL discard fragments, and SHALL reject credentials, missing hosts, non-HTTP schemes, and identities beyond the document URL limit. Every eligible surfaced URL SHALL receive a stored-document presence check lasting at most 50 milliseconds. An absent or lookup-indeterminate URL SHALL persist a node-internal, one-at-a-time recovery intent before automatic-discovery queue mutation. Its normalized identity SHALL coalesce only pending or leased work. Acknowledgement, terminal failure, or cancellation SHALL stage a durable settlement intent before releasing that identity; retry or startup SHALL complete a partial settlement idempotently so a later surfaced result can retry. Successful ingest SHALL be authorized against the live lease and SHALL attempt to persist that order's profile before recording the fetch. A profile or recrawl-schedule write failure SHALL be logged and SHALL NOT roll back an already indexed document. The discovery root SHALL be the warming fetch; the node SHALL NOT publish a second cache order while that work remains active.
* Optional link discovery SHALL be off by default and SHALL run one sweep each minute. One sweep SHALL publish automatic-discovery orders until 64 of these orders are pending, and SHALL visit at most 256 origins of stored link targets in key order. One visit SHALL request at most one page. The first request for an origin SHALL be its root page. A later visit SHALL read at most 64 targets after the stored position of that origin. It SHALL prefer a target that has a followed link from another host, and otherwise SHALL use the first target that has a followed link. A page with a stored fetch time SHALL be skipped. An origin without further targets SHALL rest for 24 hours and SHALL then start again from its first target. Each new start SHALL change between a pass with this preference and a pass that uses the followed targets in key order. Positions SHALL survive a restart. Each order SHALL fetch one page and follow no links. A failed publication SHALL end the sweep, and the next sweep SHALL request that page again.
* Public paging SHALL cache an initial 50-result assembled window plus one materialized lookahead row and extend it on demand in 50-result blocks with the same one-row lookahead up to the 500-result safety horizon. Extensions SHALL preserve the cached prefix order, append only unseen result identities, and keep extending after a short deduplicated window while the backend reports deeper matches. A failure-free response that explicitly closes the backend total or adds no new identity MAY prove exhaustion and reduce the estimate to the materialized prefix. A classified incomplete extension, a response carrying retrieval partial failures, an operational refresh error, or merely reaching the safety horizon SHALL preserve the estimate and remain non-exhaustive. Public portal page links SHALL use only materialized availability, SHALL preserve an explicitly requested non-exhaustive page, and SHALL redirect beyond the last materialized page only after authoritative exhaustion. Each session SHALL publish an immutable visible window so recent-success recovery never waits behind an active deep-page extension. The paging cache SHALL retain at most 128 sessions and 32 MiB in byte-aware LRU order, reconcile extension growth, purge expired entries on access, deeply detach retained payloads, and serve but not retain an entry that exceeds the budget by itself.
* Persistent full-text index search and document hydration MAY run concurrently with ingest, but index, delete, and batch mutations SHALL be serialized to bound concurrent segment memory and preserve mutation completion order. One batch mutation SHALL persist at most four Bleve shards concurrently, SHALL attempt every touched shard, SHALL wait for every attempt, and SHALL report the lowest-shard failure regardless of completion order. An empty cached-index batch SHALL be a strict no-op without backend delegation or cache invalidation. Every nonempty cached-index batch SHALL invalidate after its mutation attempt even when that attempt reports an error, because an earlier fallback document or Bleve shard can already be durable.
* Before search listeners open, the persistent Bleve backend SHALL warm the `_analyzer`, title, headings, anchors, body, and URL term dictionaries on every shard by reading field cardinality without a query term, result collection, document hydration, or corpus scan. The warmup SHALL stop opening dictionaries when its fixed 15-second context expires and SHALL aggregate recoverable dictionary open or close failures into one warning.
* Local ranking SHALL build a bounded strict all-term lexical candidate set before document evidence is loaded. A query with at least three distinct terms SHALL additionally build a relaxed branch requiring the ceiling of 60% term coverage; one- and two-term queries SHALL remain conjunctive, and strict matches SHALL rank before relaxed-only matches. A coverage rule requiring at least two of n optional terms SHALL visit only documents containing one of the n minus the requirement plus one terms with the lowest document frequency, SHALL stop evaluating a document once the remaining terms can no longer meet the requirement, and SHALL return the same documents and scores as the complete coverage disjunction. A strict pass SHALL skip relaxed retrieval only when it fills the requested result window and reports a strict total greater than that window; an exact pagination boundary SHALL retain relaxed retrieval. A facet request SHALL use the same rule and SHALL return the same rows and total as the request without facets. The answer of a full strict window SHALL give the total and facets of the strict matches. A union answer SHALL count only rows with proven term coverage. Its total and facets SHALL be exact only when the evidence pass examined every relaxed match. Otherwise it SHALL give a lower-bound total without facet groups. A failed relaxed search SHALL leave the strict rows with a lower-bound total and without facet groups. Pseudo-relevance expansion SHALL remain bounded and drift-controlled, SHALL NOT reduce either branch's coverage rule, and SHALL skip its second pass when the smaller of the requested result limit and its fixed 50-result activation ceiling is already full. Strict, relaxed, and fuzzy candidate plans SHALL coalesce analyzer scopes only when their actual query-token sequence equals the standard analyzer sequence; an analyzer that transforms or drops a term and every CJK dictionary term SHALL retain a dedicated clause. Serving, explanation, and learned-model training SHALL use the same local retrieval, bounded RM3, and lexical-evidence sequence.
* Candidate retrieval SHALL NOT retain raw document bodies or request Bleve term-vector locations. Disk candidate-only retrieval SHALL use a stored, non-indexed, size-bounded projection for ranking, post-filters, facets, and leading snippets; body-dependent constraints, malformed projections, and compatible legacy indexes MAY fall back to the full stored document. Stored-candidate presence SHALL inspect at most the requested result window through one ordered document snapshot and SHALL inspect another bounded window only when missing or filtered candidates require continuation; backend overfetch beyond those windows SHALL remain lazy. Within one snapshot, location and exact-row presence phases SHALL preserve input order and read distinct physical vault shards concurrently through no more than one owner per touched shard; one bbolt transaction or bucket SHALL NOT be shared between readers. A location row SHALL NOT substitute for presence of the exact ordered document row, and legacy rows SHALL retain their compatibility path. Stored-document evidence SHALL read local results in groups of ten. A pass SHALL inspect up to the first 30 candidates while the request context remains live. It SHALL inspect a further group only while fewer than ten rows are proven and an unproven relaxed candidate remains. A pass SHALL stop at 50 candidates, SHALL preserve proven candidates and safe strict tail rows when its deadline expires, and SHALL refuse unproven relaxed rows. A later visible page read SHALL NOT change ranking order. An unmeasured local projection SHALL NOT supply known full-text ranking signals. Its lexical fallback key SHALL be at least its normalized retrieval key. Adjacent exact-surface requirements SHALL carry full proximity confidence; analyzer-equivalent requirements SHALL carry lower confidence, preserve original query gaps, and receive no word-form credit during fuzzy recovery. One CJK requirement whose analyzer-position unigram/bigram groups form one coherent contiguous source sequence MAY receive the lower analyzer confidence; alternatives from scattered positions SHALL NOT form evidence, and adjacent exact CJK requirements whose byte offsets touch SHALL remain exact. Phrase and proximity preferences SHALL NOT move a relaxed-only match ahead of a strict match. A quoted phrase SHALL add only a bounded positive preference when its analyzer-normalized terms occupy their original stored position gaps in one field; it SHALL NOT exclude other all-term matches or reorder the unvalidated tail. Explicit position consumers SHALL cap matched locations per field and analyzed component. Final public results SHALL discard ranking-only position maps and learned-only field scores before session caching while retaining the independently capped body query spans; explicit explain requests SHALL retain their field scores and diagnostic trees.
* Retrieval that needs per-field ranking scores SHALL score each field leaf without building Bleve's diagnostic explanation text; only an explain request SHALL build that text.
* Local `include_domains` retrieval SHALL add a safe URL-field candidate prefilter before bounded Bleve collection, followed by authoritative stored-host suffix filtering. A domain without an analyzable URL token MAY bypass the optimization to preserve recall.
* The built-in public portal, the default operator results theme, and `/yacysearch.html` SHALL render at most six human-readable reasons for each result. The ordered list SHALL begin with local, peer, or web provenance and MAY add only positive title, heading, ordered-proximity, authority, freshness, or multi-source evidence already present on that result. Reason generation SHALL NOT execute another retrieval, call a provider, alter ranking, or add a Tavily-compatible response field.
* The live lexical ranking profile SHALL expose exactly 13 operator-safe coefficients from one catalog: title, anchor, heading, URL, and body field boosts; host authority, freshness, content quality, and short-URL priors; ordered and unordered proximity; lexical blend; and original-gap agreement. Saved values SHALL affect the next search, participate in cache identity, and share validation, persistence migration, tuning, and Admin metadata. Local rows SHALL derive term coverage and proximity from analyzer-aligned document positions. Peer, web, and legacy-RWI rows without authoritative positions SHALL derive visible title, snippet, and decoded-URL coverage plus ordered and unordered proximity from the bounded analyzer pass. Only invalid, empty, or un-analyzable visible text, unavailable analyzer infrastructure, and rows whose analyzer pass cannot finish before cancellation or deadline SHALL retain the bounded structural rule. The peer profile scorer SHALL continue to apply its prepared term evidence to title and decoded URL; web URL validation SHALL remain an admission constraint independently of final analyzer evidence. Candidate windows, evidence confidence, relaxed admission, RM3 drift controls, source fusion, diversity, graph damping, safety thresholds, and search deadlines SHALL remain fixed algorithm or safety policy rather than runtime weights. Learned feature weights SHALL change only through held-out model promotion or rollback.
* Learned ranking SHALL run in-process in pure Go on CPU, SHALL NOT require an external API, sidecar, separate trainer, native plugin, or dynamic model runtime, and SHALL preserve a complete lexical path when no learned model is active.
* Learned ranking SHALL use a versioned fixed feature catalog, an explicit evidence-presence mask, bounded model size and candidate windows, persistent active and rollback snapshots, and compare-and-swap activation. Current model formats SHALL exclude missing evidence from robust statistics and linear contributions, build tree thresholds from observed values only, and give a tree zero contribution when its path reaches a missing split. Legacy model readers SHALL preserve their original format and direct evaluation behavior. Serving, explanation, and promotion SHALL use neutral missing-value handling for legacy models.
* Learned scoring SHALL reorder at most the configured leading fused candidate window regardless of local, peer, or web provenance. A row without any known ranking evidence SHALL keep its fused slot. Serving SHALL use neutral missing-value handling for each model format. Rows after the candidate window SHALL remain unchanged. Global serving SHALL request the same bounded candidate window as local serving and SHALL NOT add provider calls or over-fetch candidates solely for learned scoring.
* Learned model evaluation SHALL request the first 100 local candidates. It SHALL apply the current denylist and the visible and lexical evidence stages used by serving. It SHALL NOT measure public recovery. It SHALL apply the serving prediction and final-ranking path through the first paging window. Top-10 metrics and serving latency SHALL use this window. Explanation SHALL use that window before it returns ten rows. Evaluation SHALL separately retrieve and rank at most 200 candidates for each held-out query. Recall at 100 and 200, navigational MRR, and safety counts SHALL use the deep list. An incomplete retrieval SHALL refuse the proposal. A complete short or empty retrieval SHALL remain valid. Training SHALL form preference pairs only from explicitly judged clusters. An explicit zero grade SHALL remain distinct from an absent judgment. Relevance metrics SHALL assign zero gain to unjudged rows without removing their positions. The report SHALL include the judged share of returned top-10 rows. Domain coverage SHALL count registrable domains.
* Learned model promotion SHALL compare the proposal with both lexical ranking and the active incumbent on the same first-page and deep pools. It SHALL require at least 20 independent held-out query clusters and a non-negative 95% cluster-level paired-bootstrap lower bound. It SHALL include chronological evidence when timestamps are present. It SHALL reject recall, discounted top-rank safety/spam exposure, named-slice, or rerank wall-latency regressions. Peer-traffic and timeout metrics SHALL be unavailable when not measured. They SHALL gate promotion only when both compared arms measured them.
* Click-derived ranking evidence SHALL be tied to a short-lived authenticated impression containing the exposed result identities, positions, and measured propensities; only bounded aggregates SHALL be retained. The response path SHALL wait at most 50 milliseconds for optional impression preparation and persistence and SHALL retain at most four context-insensitive tasks until they return. Capacity, a planning timeout, or a persistence error returned within the budget SHALL preserve the original order without capture metadata; persistence pending at the deadline SHALL continue independently in its retained slot until it returns. A completed task SHALL return its admission slot before publishing its terminal outcome, while shutdown SHALL continue to join the task through outcome delivery or abandonment before storage closes. A click SHALL wait for the matching in-flight persistence outcome before token validation. An emitted token whose persistence fails SHALL remain rejected until expiry in a bounded registry; at registry capacity new impression preparation SHALL fail without issuing a token. A comparable active revision SHALL be team-draft interleaved with the lexical baseline for online comparison; otherwise the node SHALL use adjacent FairPairs. Only statistically confident FairPairs winners SHALL become implicit relevance judgments, and team-draft credit SHALL NOT become qrels.
* Domain authority SHALL use a bounded citation sample and SHALL allow an operator to persist at most 256 canonical trusted domains or IP literals with a TrustRank blend in `[0,1]`. The default trusted set SHALL be empty. A trusted domain SHALL match the Unicode and ASCII spellings of its name. Authority, spelling, enabled swarm morphology, and YaCy host-link signals SHALL refresh from one full-corpus pass, and the next periodic pass SHALL wait, after the previous pass finishes, its complete interval or nine times that pass's busy scan time, whichever is longer. Busy scan time SHALL exclude pacing rests. The pass SHALL briefly fence document admission to capture the last key of both the legacy and admission-ordered document partitions, SHALL read through those boundaries in batches of at most 16 documents, SHALL hold the document scan admission only while it reads one batch, SHALL release each storage View before document decoding and analysis, SHALL rest for an equal time after each 100 milliseconds of busy scan time, SHALL end a rest on cancellation, SHALL defer later admissions to the next pass, and SHALL NOT make ingest writers yield as though it were an interactive read. Boundary acquisition SHALL honor cancellation. The last successfully completed bounded signal set SHALL replace one atomic vault checkpoint and SHALL load before search listeners open. A checkpoint completed within the refresh interval SHALL delay the first scan only until its original due time; a stale, future-dated, morphology-incomplete, or host-link-incomplete checkpoint SHALL remain usable while an immediate replacement scan runs. Failed or cancelled scans SHALL NOT replace the checkpoint. A periodic pass SHALL NOT scan when no stored document write has completed since the start of the last successful pass in the same process. A failed or cancelled pass SHALL NOT record its starting write state. Policy changes SHALL recompute authority immediately from the retained citation sample without starting another corpus pass or changing the corpus completion time.
* Publication, modification, first-seen, and content-change times SHALL remain
  distinct. An unknown publication time SHALL remain empty through storage,
  result projection, JSON serialization, and human display; fetch or index time
  SHALL NOT be substituted for it, and year 1 SHALL NOT be rendered as a date.
* Duplicate consolidation SHALL use persistent content identities and clusters. Similar unclustered results SHALL NOT be hard-deleted by request-time text fingerprints.
* Document ingest SHALL cluster and index the canonical committed document, including merged lifecycle dates and inbound anchors. Every accepted duplicate URL SHALL remain stored. Admin deletion, quota eviction, redirect purge, and crawl tombstones SHALL remove the document's index, outbound-anchor, and cluster lineage and SHALL refresh any surviving representative.
* The redirect purge SHALL read the stored corpus in batches of at most 100 documents. It SHALL release the scan admission between batches. It SHALL keep a versioned checkpoint in the node vault. A complete pass without a failed lineage removal SHALL record completion for the current rule version. Later boots SHALL skip the scan until the rule version changes. An interrupted pass SHALL resume from the last recorded position. A failed corpus read SHALL clear the position, and the next boot SHALL start a new pass.
* A retained published URL fingerprint SHALL be the bounded repair source for its derived content-cluster membership. Normal lookup and candidate matching SHALL treat a missing cluster projection, or one whose visible members omit that URL, as absent. The next replacement or deletion of that URL SHALL use the ordinary durable transition under the existing URL, candidate, and projection reservations to restore or clear its membership. Repair SHALL inspect only the touched fingerprint and bounded cluster members, SHALL NOT scan the cluster collection, and SHALL NOT let structural absence alone defer unrelated rows in the same ingest microbatch. A replacement SHALL reuse the prior cluster only while visible membership after earlier plans in the same batch leaves member capacity and otherwise SHALL choose a deterministic distinct cluster. Malformed stored rows SHALL remain errors.
* Existing URL-keyed document rows SHALL remain readable after upgrade without a bulk migration. New URL admission SHALL append an uncounted composite admission-and-URL row before publishing its URL locator. A missing, malformed, orphaned, or identity-mismatched row SHALL NOT poison later ingest; it SHALL remain invisible and a later ingest SHALL repair it through a new row before replacing the stale locator. Candidate presence checks SHALL validate the expected composite key without decoding the document body. URL and scan-boundary waits SHALL honor cancellation.
* Stored-document exclusion SHALL use fair exact normalized-URL boundaries rather
  than a fixed hash-stripe set. Multi-URL callers SHALL remove repeated identities
  and acquire the remaining boundaries in sorted order. Cancellation SHALL remove
  a waiter or release an admission won concurrently with cancellation. The
  registry SHALL retain at most 4,096 idle boundaries while allowing referenced
  boundaries to remain until their final release.
* Crawl ingest SHALL order live pages and tombstones by observation time, then original ID, per source URL.
  Each successful crawler claim for a new fetch SHALL receive a new identity, including after checkpoint recovery.
  Transport retries of one encoded batch SHALL retain the same identity and payload.
  The node SHALL persist the newest completed observation after its side effects and before acknowledgment.
  It SHALL skip older observations.
  An equal identity SHALL require matching retained payload evidence before acknowledgment without repeated effects.
  A conflicting payload or equal legacy identity without evidence SHALL be refused.
  A newer successful observation MAY replace a legacy record.
* The node SHALL coalesce at most 64 ready crawl-ingest deliveries and 64 MiB of their encoded JSON in arrival order for grouped document, index, metadata, posting, stale-sweep, and recrawl work. A partial group SHALL wait no longer than ten milliseconds and SHALL stop waiting when its context is cancelled.
* One grouped crawl ingest SHALL replace outbound-anchor sources in ordered groups of at most 16. Each replacement SHALL aggregate all changed-source contributions once, project affected targets in sorted pages of at most 256 exact target URLs, and SHALL hold no unrelated URL boundary. The replacement SHALL store each target's inbound-anchor contributions and SHALL NOT rewrite or re-index a stored target document. A stored target whose effective inbound anchors change SHALL instead receive a durable refresh mark naming the replaced sources; marks for one target SHALL merge, and a mark that would name more than 256 sources SHALL cover all sources. A target mutation transaction SHALL contain at most 512 physical rows and 8 MiB of encoded keys and values; byte pressure MAY split one target page across transactions. After every target page has been stored, the at-most-16 sorted final publication rows SHALL be divided into deterministic subtransactions whose conservative encoded ceiling is at most 64 MiB; one source row above that ceiling SHALL fail before target projection. A storage-capacity or page failure SHALL leave every prior publication authoritative. Anchor contributions and refresh marks MAY commit independently before a page failure; reopening the vault alone SHALL NOT be described as recovery of a missing mark or unfinished source publication. A later publication-subtransaction failure MAY leave earlier source rows committed and later rows unchanged. Either failure SHALL redeliver the original ingest group before later metadata, postings, or acknowledgements advance; replay SHALL recompute the remaining aggregate and converge idempotently, including when a refresh ran between attempts. A subsequent identical replacement SHALL leave the completed state unchanged.
* Each stored document write SHALL also store a compact inlink summary in the same transaction. The summary SHALL hold the document admission, a checksum of the stored document bytes, and the inbound anchors. Anchor target preparation SHALL use the summary only when its admission and checksum match the stored document. Otherwise, preparation SHALL validate the stored document shape and read its identity and inbound anchors without retaining extracted text. It SHALL then store a new summary with the target mutation. Document deletion SHALL delete the summary. The stored document format SHALL remain unchanged.
* The node SHALL refresh marked targets in the background every ten seconds, in pages of at most 64 targets, until no mark remains. A refresh SHALL lock the page's targets, recompute their inbound anchors and offer the changed documents to the index. It SHALL successfully commit all changed documents before removing any of the page's marks in separate updates, retaining the same target locks through both phases. Each phase SHALL use transactions of at most 512 physical rows and 8 MiB; one document above that byte ceiling SHALL commit alone. A missing or unchanged target SHALL lose its mark without a document write or re-indexing; deleting its mark remains a storage write. An index or document-commit failure SHALL retain the page's marks for a later pass, including after reopen. A mark-cleanup failure MAY leave already-current targets marked; replay SHALL remove their marks without rewriting or re-indexing their documents. These phases SHALL NOT imply cross-shard atomicity. A document revision read SHALL apply a pending mark. Search MAY show a marked target's previous anchor text until its refresh completes; failed passes MAY extend the delay.
* An outbound-anchor replacement SHALL change only the inbound anchors contributed by its replaced sources. Anchor text submitted with a stored target document from any other source SHALL remain on that document until a later submission of the target replaces it; submitted anchor text from a replaced source SHALL be superseded by that source's current anchors.
* Safety filtering, persistent cluster consolidation, diversity, host crowding, requested date ordering, and paging SHALL run once after learned scoring.
* Peer-supplied results SHALL be capped at the requested row count, and reported remote totals SHALL count deduplicated rows in hand rather than peer-claimed join counts. One federated query SHALL retain at most 8 MiB of peer response data, 1,024 metadata rows, and 65,536 index-abstract entries across all exact and morphology passes; it SHALL start at most 32 peer HTTP attempts in total. Ordinary peer fetches SHALL additionally admit at most 32 attempts process-wide. Multiword speculative abstract jobs SHALL consume at most 20 of the per-query attempts and additionally share eight process-wide morphology slots inside the ordinary ceiling, so one expanded query cannot occupy every ordinary slot; single-word variant and secondary metadata calls use the total and ordinary process ceilings. Peer response work SHALL reduce through a bounded stream. Local admission or response-budget exhaustion SHALL NOT lower peer reputation. Every emitted peer row SHALL visibly contain exact or single-analyzer morphological evidence for a quorum of the content terms in its title, snippet, or decoded URL. A query with one or two content terms SHALL require every term. A longer query SHALL require 60 percent of its content terms, rounded up, and at least one term fewer than all. This quorum SHALL NOT exceed three terms, or the number of mixed letter-and-digit identifiers when that number is larger. The evidence SHALL contain every mixed letter-and-digit identifier of the query. The denylist SHALL run before page proof. When fewer than 10 rows are kept, at most 10 minus the number kept of the otherwise-unmatched peer rows MAY gain evidence from cached or fetched page text. The page stage SHALL have a budget of at most 1,000 milliseconds and SHALL permit at most 40 concurrent fetches process-wide, which is 10 for each of four parallel searches. The guarded egress client and 1 MiB page limit SHALL apply. These limits SHALL also apply to the portal and `/yacysearch`. Matching pages SHALL receive an excerpt containing the complete evidence span. Confirmed mismatches, fetch failures without visible evidence, disabled-fetch rows, and unmatched rows beyond the rescue cap SHALL be removed before zero-result recovery and before web-result fusion, and reported totals SHALL be adjusted; in `always` mode the provider request MAY already be in flight concurrently. Content/script evidence SHALL take precedence over an untrusted peer language label, and the quorum SHALL match within one analyzer branch. Fetch concurrency and fetched-text cache memory SHALL be process-wide and bounded. `verify=false` SHALL skip network rescue but SHALL NOT bypass visible-evidence admission; `verify=cacheonly` SHALL never initiate a fetch. A peer row SHALL carry its YaCy `mod` day as its result date when that value is a valid `yyyyMMdd` day that is not more than one day in the future. Otherwise, the peer row SHALL stay undated.
* A resource-producing `/yacy/search.html` request to a Yago peer MAY negotiate namespaced query-match evidence version 1 and SHALL carry the exact normalized wire requirements used to interpret response ordinals. An index-abstract-only request SHALL NOT negotiate evidence. A cooperating peer SHALL derive evidence only from a locally stored document and SHALL key it by the returned resource hash. One request SHALL inspect at most 32 resource candidates, 2 MiB of stored source, 128 KiB of retained base64 wire values, and 100 milliseconds; one document SHALL inspect at most 512 KiB. One resource SHALL retain at most a 2 KiB snippet, 128 snippet ranges, 128 absolute body ranges, five named fields, 32 requirement entries per field, 64 positions per requirement, 256 positions in total, and 16 KiB of JSON before base64 encoding. The receiver SHALL independently validate the registered analyzer, visible-script compatibility, resource identity, exact request ordinals, UTF-8 boundaries, monotonic ranges and positions, allowed fields, and every bound before ranking. A missing, unsupported, malformed, or incompatible extension SHALL leave the existing bounded visible-field analyzer available. For a primary request without a URL allowlist, the serving peer SHALL enable analyzer-backed recall only when the exact query-hash multiset equals the word hashes of those wire requirements; a URL-bounded secondary request SHALL remain confined to its explicit resource allowlist. The serving peer MAY then use the validated wire requirements for its bounded analyzer-backed candidate search, merge analyzer-ranked metadata before deduplicated legacy RWI rows under the ordinary result cap, and then derive evidence independently for the merged rows. Only the requester MAY subsequently apply its local one-to-one single-word ordinal mapping to the original ranking requirement. Unsupported constraints or analyzer-search failure SHALL leave the exact RWI response intact. When duplicate peer rows identify the same URL, rank and reputation contributions SHALL remain fused independently while the retained row upgrades to the strongest authoritative analyzer, snippet, body-range, and field-position payload before final ranking. Stock YaCy requests and responses SHALL remain unchanged.
* Every negotiated query-match evidence item SHALL explicitly list the complete analyzer-relevant ordinal set and the subset absent from all analyzed fields. The position allocator SHALL retain at least one witness for every present relevant ordinal before additional positions. The receiver SHALL reproduce the analyzer-relevant set locally and reject any item whose present and absent ordinals do not form its exact non-overlapping partition.
* The node SHALL expose a Tavily-compatible `POST /search` endpoint backed by exact/morphological local search, YaCy/yago peers, mutually exclusive bounded local-exact rescue after an empty incomplete exact stage or local fuzzy recovery after an honest miss, and the optional DDGS provider. Every supported depth SHALL use the shared global local-plus-peer pipeline. DDGS SHALL supplement fewer than 100 verified unique primary candidates before pagination in `enabled` mode, with the applicable bounded local recovery running concurrently. `always` SHALL start web retrieval alongside primary retrieval. It SHALL be a drop-in Tavily Search API surface: it SHALL return only Tavily-shaped fields, SHALL NOT carry yago-specific provenance markers, and SHALL NOT provide a general-purpose browsing interface.
* Tavily-compatible JSON request bodies SHALL be limited to 64 KiB and SHALL contain exactly one JSON value. Raw-content search, extract, crawl, and map SHALL require an authenticated raw scope, admit at most four requests process-wide, run for at most 30 seconds, and cap both retained response data and encoded output at 16 MiB. One live fetch SHALL default to the 4 MiB per-fetch response ceiling, SHALL accept a lower configured limit, and SHALL reject an over-limit page rather than parsing a truncated document. Crawl and map SHALL attempt at most 200 pages per request; map SHALL retain discovered URLs without page text.
* A default Tavily-compatible search result SHALL contain `title`, `url`, `content`, `raw_content:null`, and a bounded score that decreases with served rank. It SHALL NOT expose internal source provenance. `published_date` SHALL be emitted only for news and normalized to `YYYY-MM-DD`; favicon and image fields SHALL follow their request flags and image entries SHALL use URLs or described objects as requested. A successful response SHALL carry `request_id`. Every error response SHALL contain only `detail.error`, without a request ID or a second Yago error object.
* Tavily-compatible search SHALL accept `first_seen_start` and `first_seen_end`, a yago extension with no upstream Tavily equivalent, encoded as inclusive `YYYY-MM-DD` dates whose end bound covers the whole end day, and SHALL refuse a malformed or reversed first-seen window with the same detail-only HTTP 400 envelope as `start_date` and `end_date`. The window SHALL bound the time this node first saw a document and SHALL remain independent of publication: `published_date` SHALL keep reporting only a credible publication date and SHALL NOT be substituted from the first-seen time, a first-seen bound SHALL NOT be produced implicitly by `time_range`, `days`, or `topic`, and SHALL NOT reshape freshness ranking, which decays publication age. Both bounds SHALL be applied over the stored document, SHALL keep the disk backend's hit loop hydrating far enough to report an honest total, and SHALL be part of the local result-cache identity. A document carrying no first-seen time SHALL NOT qualify under an active first-seen bound. First-seen SHALL remain a property of this node's own index, because peers neither send nor receive it: retrieval SHALL stay local-plus-peer, a served row this node does not hold SHALL drop under an active first-seen bound, and a window that retains no row SHALL return HTTP 200 with an empty result list rather than a failure. A first-seen-bounded request SHALL NOT consult the external web-search provider, whose rows carry no first-seen time and would all drop, and SHALL therefore seed no crawl URLs from that provider.
* Every Tavily-compatible search depth SHALL use global local-plus-peer retrieval with `verify=ifexist`. With click-exposure randomization disabled, equivalent root-portal and Tavily `advanced` text requests SHALL preserve the same canonical URL order after cluster deduplication. Equivalence SHALL require the same query, parsed filters, false safe-search policy, result limit, and effective web-fallback consent. The Tavily score field MAY encode served rank but SHALL NOT reorder the canonical rows.
* Tavily-compatible extract SHALL accept one URL or at most 20 URLs, default to basic Markdown, permit one through five chunks only with a query, and accept a timeout from 1 through 60 seconds with depth-specific defaults of 10 and 30 seconds. Each stored-document lookup SHALL last at most 250 milliseconds. When guarded fetch-on-extract is enabled and the request budget remains, an uncached URL or a lookup deadline SHALL proceed to direct fetch within that remaining budget. Direct fetch SHALL accept HTML, XHTML, plain-text, Markdown, and PDF responses, SHALL return plain-text and Markdown bodies verbatim, and SHALL return the embedded text of a PDF, failing when the PDF has no readable text. An exhausted request deadline, disabled fetch path after a lookup deadline, or direct-fetch failure SHALL become a per-URL failure and SHALL preserve completed URLs in an HTTP 200 response; a non-deadline storage failure MAY remain an endpoint error. Crawl and map SHALL default to depth 1, breadth 20, limit 50, and external links allowed. They SHALL accept depth 1 through 5, breadth 1 through 500, and a positive limit while clipping retained traversal to the node's 200-page cap. Crawl SHALL permit one through five chunks only with instructions. Crawl and map SHALL accept timeouts from 10 through 150 seconds while remaining subject to the node's stricter 30-second hard deadline.
* Tavily-compatible answer generation SHALL remain deterministic and extractive. `auto_parameters` SHALL report normalized topic and depth without intent inference; `country` SHALL be validated without implying a geographic boost; finance SHALL use the general retrieval path. Extract depth SHALL NOT imply a separate extraction engine. Extract queries and crawl instructions MAY select bounded lexical chunks, but instructions SHALL NOT guide traversal and map instructions SHALL NOT alter discovery. The node SHALL NOT claim proprietary semantic reranking, model-guided crawl, upstream Tavily search, or image ranking. When `include_usage` is true, a successful response SHALL report request-local compatible units derived from completed work: executed basic, fast, and ultra-fast searches use one unit and advanced uses two; extract counts complete groups of five successful results with the depth multiplier; map counts complete groups of ten successful pages with the instructions multiplier; crawl adds its mapping and extraction units. These units SHALL NOT be represented as billing, an account balance, external-provider spend, or evidence of an upstream Tavily call.
* Admin-minted API keys holding the required scope SHALL authenticate Tavily-compatible search, extract, crawl, and map in every access mode. Scoped-only enforcement SHALL disable only the optional legacy static token. API-key lookup and last-used persistence SHALL share a 32-slot process-wide nonblocking admission across admin operations and Tavily-compatible search, extract, crawl, and map. Saturation or authentication storage unavailability SHALL return `503` with `Retry-After`; per-key throttling SHALL return `429` with `Retry-After`. Last-used time SHALL be persisted only after per-key rate-limit admission.
* The node MAY query an external DDGS provider according to one operator mode. `disabled` SHALL not install or call the provider, `explicit` SHALL require request-level consent and supplement fewer than 100 verified unique primary candidates, `enabled` SHALL automatically use the same supplementation threshold, and `always` SHALL automatically run alongside local and swarm retrieval for every eligible global query. `always` SHALL NOT weaken local-scope or content-domain gates. The bounded operator-bearing submitted query SHALL be retained separately from the bare local/swarm terms and sent to the provider. Internal Unicode dash punctuation SHALL form word boundaries for local and provider retrieval; a leading ASCII minus SHALL remain exclusion syntax, and structured modifier values SHALL remain intact. DNS-name and IPv4 `include_domains` values SHALL additionally narrow the provider request through `site:` syntax only when the complete URL-encoded expression fits the fixed provider-query ceiling. IPv6 literals SHALL retain the bounded base provider query because DDGS does not define an unambiguous IPv6 `site:` operand. Include domains SHALL narrow the local Bleve URL-field candidate set when an analyzable token exists; otherwise that step SHALL use the complete local candidate path. Returned rows SHALL remain authoritatively filtered by every structured constraint verifiable from their URL, title, and snippet, including normalized DNS or IP domain, site, TLD, file type, in-URL text, and excluded terms. A request with `safe_search=true` SHALL override the configured provider preference for that request, SHALL use the strongest documented filter of an eligible engine, and SHALL exclude engines without an implemented filter before egress. A row fetched under that requirement SHALL retain distinct internal provider-filter evidence through normalization and caching; the common safety boundary SHALL admit that evidence only from external web search, and SHALL continue to reject unknown web rows. Provider-cache identity SHALL include verification mode, the request safe-search policy, and every structural constraint. Internal result provenance SHALL remain `ddgs`; the public portal and Admin SHALL render plain `web`, YaCy HTML SHALL render `[web]`, and Tavily-compatible payloads SHALL carry no provider marker. External web search SHALL be disabled by default and SHALL route outbound queries through the egress guard. Cached provider responses SHALL be normalized to at most 20 rows per query with bounded title, URL, snippet, and provider-filter evidence fields and SHALL share a 4 MiB/256-entry byte-aware cache. If no row passes verification, the provider SHALL return an empty answer if any engine supplied parsed results. Otherwise, the provider SHALL report the web source as unavailable or failed.
* The provider SHALL pause each failed web engine independently. The local pause SHALL start at 30 seconds and double after each failed recovery to a maximum of 15 minutes. A longer valid `Retry-After` on a non-200 response SHALL extend the pause. After the pause, the provider SHALL admit only one eligible search to test the engine. The provider SHALL NOT send background searches. Cancellation SHALL release the recovery request without increasing the pause. A page with parsed results SHALL reset the pause before relevance filtering.
* Web engine diagnostics SHALL distinguish HTTP status, challenge markup, pages without parsed results, and request, read, and parse failures. Only HTTP 429 SHALL set `rateLimited` to true. Engine diagnostics SHALL NOT include queries, URLs, response bodies, or raw headers.
* The node MAY expose, only when an operator explicitly enables it, a public search portal on its public HTTP port, separate from the admin UI, styled after early-2000s Yandex and progressively enhanced so it renders and searches in legacy browsers and on mobile without client JavaScript. It SHALL be disabled by default and SHALL expose only search surfaces, never admin APIs, and SHALL honor the configured query-privacy mode.
* The node SHALL answer YaCy-compatible RWI capacity and status queries, including per-word RWI URL counts and zero-valued wanted-object probes.
* The node SHALL preserve YaCy compact seed compatibility while limiting a decoded seed to 32 KiB, 128 properties, 128 bytes per property key, 8 KiB per generic property or news value, and 256 bytes for its name. Bootstrap import SHALL retain at most 4,096 seeds and 16 MiB. Peer selection SHALL use an owned, mutation-invalidated, context-aware snapshot limited to 4,096 peers and 16 MiB instead of rescanning the complete roster for every search.
* The node SHALL export YaCy-compatible shared blacklist files named in its configured data directory's YaCy settings after peer network-unit authentication.
* The node SHALL export YaCy-compatible peer profile properties from its configured data directory when a profile file exists.
* Shared-blacklist export SHALL admit at most four requests before form parsing and SHALL share a 16 MiB aggregate budget across configuration input, owned list names, list input, and encoded output. Peer-profile export SHALL admit at most four requests, read at most 1 MiB, retain at most 1,024 properties and 1 MiB of owned property data, and encode at most 2 MiB. Either route SHALL return its compatible empty success response instead of partial data after overflow or cancellation.
* The node SHALL export a YaCy-compatible host-link index counted from stored document outlinks per source host, bounded during the shared background corpus pass, retained in its atomic checkpoint, and served from an immutable snapshot without scanning document storage in a peer request.
* The node SHALL run configured crawl jobs and ingest crawler-produced documents, metadata, and postings.
* Before crawler ingest performs any storage side effect, the node SHALL
  snapshot-authorize the exact worker, process session, lease, and run under the
  lease-mutation boundary. It SHALL release that boundary before document,
  search-index, URL-metadata, posting, stale-sweep, or recrawl storage begins. A
  failed snapshot SHALL reject the submission before storage. A successful
  snapshot SHALL be the linearization point for the idempotent absorption and
  SHALL NOT retain a lease lock while storage completes.
* The crawler SHALL use separate gRPC connections for control traffic and bulk
  ingest. Orders, heartbeats, settlement, and progress SHALL NOT share the
  transport connection used for ingest payloads.
* A crawl order MAY carry explicit automatic-discovery priority. The node SHALL
  persist that priority through lease, requeue, and restart without deriving it
  from a profile name. The node SHALL select recrawl-index orders first. While a
  normal or automatic-discovery order waits, the node SHALL select no more than
  three consecutive recrawl-index orders before that order. When no such order
  waits, recrawl selection SHALL remain work-conserving. The node SHALL persist
  the consecutive recrawl count with the lease. A recrawl lease SHALL NOT change
  the automatic-discovery burst counter. When the node does not select a
  recrawl-index order and discovery priority is enabled, it SHALL select no
  more than three automatic-discovery orders before a waiting normal order. When
  disabled, it SHALL preserve FIFO admission order across those two classes. A
  current crawler SHALL retain the explicit priority on each frontier run and
  dispatch no more than three due automatic-discovery pages before a due normal
  page. This page selection SHALL remain work-conserving, SHALL retain run fairness
  and value scoring within each class, and SHALL use the existing class-neutral
  scheduler when priority is disabled.
  Every pending payload SHALL remain in the established canonical order bucket.
  Secondary priority indexes SHALL contain keys only. A bounded background pass
  SHALL move existing recrawl keys to the recrawl index. It SHALL retain order keys
  and payloads unchanged, retry failed pages with a bounded delay, resume after
  interruption, and not repeat after completion. It SHALL restore a missing recrawl
  index entry from a pending canonical payload.
  An older node SHALL NOT lease recrawl-index orders. They SHALL remain pending
  unless the queue is cleared. A newer node SHALL lease them after roll-forward.
  Recrawls admitted by an older node after pass completion SHALL remain leaseable
  in the normal or automatic index without recrawl priority. An older node can
  leave stale recrawl keys after clearing. A current node SHALL prune them when a
  crawler requests work. Until then, they MAY reduce recrawl sweep capacity. The
  node SHALL recover an unsettled lease's priority from its retained order payload.
* Before it claims due pages, the recrawl sweeper SHALL read the pending recrawl
  depth. It SHALL claim no more than 256 minus that depth. When no capacity remains,
  it SHALL leave due pages at their existing due times.
* Each swarm- or web-discovery maximum-pages setting SHALL cap the complete
  automatic crawl task, including every admitted host. The ordinary crawler
  whole-run maximum MAY reduce that task cap but SHALL NOT increase it. The
  automatic task cap SHALL also remain its per-host ceiling.
* The node SHALL carry the current named swarm- and web-discovery depth,
  per-host, and whole-run ceilings in its typed crawler runtime policy. A
  current crawler SHALL apply those ceilings when compiling a matching
  automatic-discovery order without changing the stored profile handle or
  order identity. A reduced whole-run ceiling SHALL request graceful worker
  session recovery and SHALL bound pending, leased, and checkpointed work, not
  only orders created after the setting change. Ordinary manual orders SHALL
  retain their recorded budgets. A recrawl order SHALL fetch the due URL only
  and SHALL NOT follow links.
* Recovery of a historical automatic-discovery checkpoint whose missing,
  unlimited, or broader whole-run value exceeds its positive per-host ceiling
  SHALL derive the stricter task cap. Excess pending pages SHALL be removed
  newest-first in bounded atomic batches so the oldest work remains. Completed
  totals, visited history, and host admission totals SHALL remain truthful.
  Durable discarded-page accounting SHALL make repeated crash and restart
  recovery idempotent. If already completed work meets the cap, recovery SHALL
  remove every pending page and settle the run successfully.
* The node and crawler SHALL expose the same automatic-discovery-priority
  bootstrap value. Before opening its order stream, the crawler SHALL make one
  heartbeat attempt bounded to one second. A successful response SHALL apply the persisted
  node value before intake. A failed attempt SHALL leave the crawler bootstrap
  in effect until a periodic heartbeat succeeds and applies the node value live.
* The node SHALL expose a live 1–256 page-fetch-worker setting per connected
  crawler process. It SHALL deliver the latest value over the heartbeat control
  plane, including after a crawler reconnects. The crawler SHALL stop new intake,
  drain the current fetch group, and apply the latest requested size without a
  process restart. This setting SHALL NOT be described or enforced as a limit on
  crawl runs or queued tasks.
* The node SHALL interpret `crawler.max_pages_per_second` as one live
  fleet-wide page-fetch start ceiling across every connected crawler process and
  active crawl task. Zero SHALL remain unlimited. At a finite value the node
  SHALL issue non-bursting fetch-start leases with server-relative windows,
  rotate waiting worker sessions, and SHALL NOT reclaim a missed slot. Each
  base window SHALL span the smaller of the current slot interval and a
  250-millisecond reservation horizon. A crawler SHALL measure its preceding
  completed lease RPC from request start through response receipt, cap that
  delivery allowance at one second, and freeze it for the complete next
  sequence. `FetchStartLeaseRequest.permit_delivery_allowance_nanoseconds` SHALL
  be additive field 6. The node SHALL add the reported allowance to that
  sequence's base windows and SHALL reserve the complete enlarged final window
  before another batch. An omitted or zero allowance SHALL retain the
  base-window behavior. A
  crawler SHALL conservatively intersect each window using the response receive
  time for opening and the request send time for closing, and SHALL preserve the
  configured interval between permits actually consumed. A delivery spike beyond
  the preceding allowance MAY empty a window, but SHALL NOT create catch-up
  capacity; its measured allowance applies to the following sequence. The
  crawler SHALL also discard an expired,
  disconnected, or stale-generation window. Its local process budget SHALL remain an additional
  smoother before the authoritative fleet admission. Lease demand SHALL include
  only context-live queued fetches and SHALL be bounded by the current 1–256
  worker setting. Node restart SHALL hold a finite schedule quiet for one lease
  lifetime. Changing from unlimited to finite or decreasing a finite value SHALL
  fence every active order stream before a new-rate permit is used. Increasing a
  finite value MAY retain a capable stream but SHALL fence an incapable one.
  `WorkerRegistration.fetch_start_leases` SHALL advertise capability. A finite
  node SHALL reject a stream without it, and a current crawler SHALL fail closed
  when a legacy node returns `Unimplemented`; legacy local behavior MAY continue
  only while the configured value is zero.
* The node SHALL expose a separate live 1–256 active-crawl-task limit per
  connected crawler process, defaulting to 32. The crawler SHALL hold one slot
  from prepared-order admission through terminal completion. Excess ordinary
  and recovered orders SHALL wait without activating another frontier or
  periodic progress reporter. Increasing the value SHALL wake waiting work;
  decreasing it SHALL preserve already active tasks and block replacements until
  occupancy falls below the new limit. This setting SHALL remain independent of
  page-fetch workers, per-run rate, host politeness, and queued order capacity.
* A current crawler heartbeat SHALL carry optional presence for its number of
  occupied page-fetch worker jobs from job start through fetch, parsing, and
  result publication. An explicit zero SHALL remain distinguishable from an
  absent legacy measurement. The node SHALL accept activity only from a worker
  with a registered order stream, count each worker identity once across
  overlapping streams, and remove its activity after the last matching stream
  disconnects. A runtime with no connected crawler SHALL expose known zero
  activity against its configured per-crawler limit. A mixed fleet with any
  connected crawler omitting the measurement SHALL expose activity as unknown.
  Aggregate capacity SHALL equal connected worker identities multiplied by the
  live per-crawler setting. Older nodes SHALL ignore the additive heartbeat
  field, and current nodes SHALL treat an omitted measurement as unknown.
* Crawl progress submission SHALL be nonblocking and ordered by run phase.
  Periodic phases SHALL be distributed across the reporting interval, at most
  one progress RPC SHALL run per worker, an in-flight generation SHALL remain
  immutable, and later adjacent running snapshots for the same run MAY coalesce
  into one pending replacement. Ready terminal heads SHALL take priority, a
  replacement SHALL NOT bypass another ready run, and terminal snapshots
  admitted to the queue SHALL retry with bounded jittered backoff. A NAK
  redelivery MAY reopen the same run identity, and admitted phases SHALL retain
  their `terminal → running → terminal` order through graceful-shutdown drain
  attempts. At the hard queue capacity, a terminal phase SHALL evict only an
  expendable singleton running phase; if every slot belongs to a protected phase
  chain, the new phase SHALL be logged and dropped without collapsing that chain.
* After exact lease, worker, session, and run authorization, the node SHALL reuse
  that authorized run target for control reconciliation and progress recording.
  It SHALL NOT scan the complete lease bucket a second time for the same running
  report. It SHALL cache the successful worker assignment for that active run,
  skip persistent directive reconciliation for later reports from the same
  worker, reconcile a worker migration before replacing the assignment, and
  remove the assignment only after successful run completion. Human-facing run
  identities derived from byte provenance, including
  crawler progress warnings, SHALL use lowercase hexadecimal text rather than raw
  bytes.
* The node crawl-run registry SHALL retain every active run. Its configured
  capacity SHALL bound only recent terminal history. Active-run accounting SHALL
  update with each accepted state transition without scanning the registry, and
  terminal eviction SHALL be deterministic by update time and run identity.
* Every retained per-URL crawl outcome SHALL have exactly one terminal class:
  fetched, indexed, failed, robots denied, duplicate, or skipped. Aggregate
  fetched and failed counters SHALL NOT be mutually exclusive: an accepted
  response body that later fails parsing or processing SHALL increment both once.
  The Admin failure rate SHALL divide failed by fetched plus failed and SHALL
  remain bounded from zero through 100 percent. Protocol attempts and retries
  within one page job SHALL NOT create additional aggregate outcomes.
* The crawler Prometheus surface SHALL expose parser failures separately from
  fetch failures. `yacy_crawler_parse_failures_total` SHALL advance once when an
  accepted response body produces no indexable document through any enabled
  parser; it SHALL NOT count transport failure or browser retry attempts.
* A crawler report SHALL retain at most 64 recent per-URL outcomes. Each URL SHALL
  be at most 2,048 bytes and each stable operator reason SHALL be at most 160
  bytes. Reasons SHALL identify URL parsing, fetch or robots rejection,
  unsupported content, parsing, indexing, ingest delivery, page directives,
  profile policy, redirect admission, or document removal without carrying page
  content or raw provider or parser errors. An unavailable HTTP status SHALL be
  rendered explicitly as unavailable rather than as zero.
* Running progress SHALL carry the immutable effective whole-run and per-host page
  maxima separately and SHALL mark the pair unavailable when legacy evidence is
  absent. Terminal settlement SHALL derive both maxima from the authoritative
  leased order rather than trusting terminal client fields. Admin run summaries
  and detail views SHALL preserve the same separate values; zero whole-run maximum
  and the contract's unlimited per-host sentinel SHALL render as unlimited.
* Five consecutive typed host-availability failures within one crawl run SHALL
  retire only that host's remaining queued pages. A served response SHALL reset
  the host evidence. URL-specific gone, unsupported-media, ordinary client,
  robots, cancellation, and permanent egress-policy outcomes SHALL NOT retire a
  healthy host. A single-host run SHALL then finish normally, while a multi-host
  run SHALL continue its remaining hosts.
* Recording a crawl state transition SHALL NOT wait for durable event-log I/O.
  Event persistence SHALL use a bounded asynchronous queue and a bounded
  node-shutdown grace. After the five-second queue-drain grace expires, the node
  SHALL cancel the persistence worker and wait no more than five additional
  seconds for writer quiescence. If the writer remains active, the node SHALL
  report an error, skip vault close rather than race an active transaction, and
  exit through the scan-based recovery path on its next startup.
* Node HTTP shutdown SHALL reserve part of its fixed total deadline for forced
  connection close and bounded handler drain. An elapsed graceful phase SHALL
  count as a clean stop only when forced close and handler drain both complete;
  unexpected shutdown, close, and drain failures SHALL remain errors.
* The node SHALL let local crawl dispatch jobs mark start seeds as normal URLs,
  explicit sitemaps, or explicit sitelists.
* Before frontier admission, the crawler SHALL reject a discovered link whose URL path unambiguously names a disabled parser family or a known unsupported container format. The start URLs of an automatic-discovery order that is not a recrawl SHALL pass the same link rules as a discovered link. Other explicit seeds SHALL remain eligible for one fetch, and extensionless routes, unknown suffixes, and suffix-like query values SHALL remain eligible so response media type can decide routing.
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
  document-backed full-index rebuild. The background filter upgrade SHALL remove
  an entry without the current filter version only after the document store
  proves that its document is absent. It SHALL keep an entry when the stored
  record is corrupt or the presence check fails.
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
* Writes that the sharded vault serializes after shard contention SHALL commit
  together. The writer that gains the contended path SHALL apply up to 32
  queued updates in one transaction and commit it once. When any update in that
  group fails, panics, or reaches an unreadable shard root, the group SHALL roll
  back and every member SHALL run again alone, so each caller observes only its
  own outcome. A failed group commit SHALL be reported to every member. A writer
  cancelled before its group forms SHALL write nothing.
* Shard startup SHALL confine existing manifest reads and startup-lock opens
  to the selected vault directory. Relative symbolic links that remain inside
  this directory SHALL be accepted. Absolute links and links that leave the
  directory SHALL be refused. This boundary SHALL NOT imply lifetime engine
  ownership or exclusive control of directory contents.
* Shard startup SHALL quarantine only the exact bbolt checksum error.
  Operational, invalid-database, unsupported-version, wrapped, combined, and
  unknown errors SHALL stop startup without quarantine or replacement.
  Quarantine SHALL NOT overwrite an existing archive path.
  Archive failure SHALL prevent replacement. Replacement failure SHALL retain
  the archive. Failed startup SHALL attempt to close each shard opened earlier.
  The checksum diagnostic MAY conceal mixed-version metadata.
  This classification SHALL NOT imply complete format validation or exclusive
  process ownership across inode-replacing compaction.
* A shard reopened after compaction or split SHALL keep the vault's current
  deferred-fsync mode.
* Shard mapping extension SHALL run for at most one shard at a time. A waiting
  extension SHALL stop on cancellation and release its pending request. Before
  the node closes a shard for extension, and before it closes a new compaction
  or split file, it SHALL persist the bbolt freelist with one synchronized empty
  transaction. A failed checkpoint before extension SHALL log WARN and SHALL NOT
  stop the reopen. A failed checkpoint of a new file SHALL fail that maintenance
  step.
* The serving sharded vault SHALL keep bbolt freelist persistence disabled on
  ordinary write transactions. A clean close SHALL take exclusive storage
  quiescence, force transaction synchronization and freelist persistence for
  each shard, commit exactly one checkpoint transaction, and close every
  shard even when an earlier checkpoint or close fails. For a shard with an
  eligible RWI filter, that transaction SHALL also store the new filter
  generation. Otherwise, or after a failed generation commit, it SHALL be empty. A successful durable
  checkpoint SHALL NOT issue a redundant explicit sync. After a checkpoint
  failure on a shard that used deferred fsync, close SHALL attempt one
  best-effort explicit sync and SHALL return every checkpoint, sync, and close
  failure together. An unclean stop SHALL retain bbolt's scan-based freelist
  reconstruction. Top-level node shutdown SHALL wait for active event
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
* The admin Crawler page SHALL provide durable named crawl-profile create, update,
  apply, list, and delete operations. The library SHALL retain at most 128 profiles;
  names SHALL contain at most 80 UTF-8 bytes and be unique after canonical case and
  whitespace normalization. Saved profiles SHALL contain crawl behavior but SHALL
  NOT contain seed URLs. Applying a saved profile SHALL populate a new dispatch;
  updating or deleting it SHALL affect only future dispatches and SHALL NOT mutate
  an active run.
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
* The admin Index page SHALL expose extraction refresh only as an explicit
  operator action when document reading and crawler dispatch are available. One
  submission SHALL examine an explicit 1-through-100 raw storage-record limit,
  SHALL queue only visible documents whose extraction generation is below the
  current generation, and SHALL skip current or newer documents. It SHALL report
  examined records, visible documents, outdated documents, skipped documents,
  newly queued URLs, already accepted URLs, and whether continuation remains.
* An extraction-refresh pass SHALL capture the initial high keys of both legacy
  and admission-ordered document partitions and carry those boundaries plus its
  position in a bounded continuation token. The captured ends SHALL prevent
  continuous ingest from extending the pass but SHALL NOT be described as a
  transactional snapshot. A failed dispatch SHALL retain the input position for
  retry. A stale batch SHALL enter the existing durable crawl dispatcher with an
  idempotency identity bound to the operator action and continuation. The node
  SHALL NOT scan or queue extraction refresh automatically and SHALL expose no
  environment or runtime-setting knob for it.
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
  admission.
* The crawler SHALL terminate invalid crawl orders, deterministic malformed seed
  content, permanent admission failures, and explicit operator cancellation. It
  SHALL NAK retryable network, server, throttle, timeout, expansion, and ingest
  delivery failures. Graceful process shutdown SHALL retain unfinished checkpoint
  state and leave its session-aware lease unsettled for same-worker adoption even
  after the process-session deadline;
  it SHALL NOT turn an operator cancellation into redelivery. Transient order
  settlement failures SHALL retry idempotently while heartbeats remain live and
  stop within a bounded shutdown window.
* A NAK SHALL durably clear the lease owner and defer global availability for five
  seconds. The lease sweeper SHALL service that deadline without immediate
  redelivery or sub-second polling. Node restart SHALL preserve an unexpired retry
  deadline. A legacy terminal settlement SHALL remain idempotently replayable for
  24 hours after settlement and SHALL fail at that horizon even when asynchronous
  cleanup has not yet removed its row. A tokenized rich terminal snapshot SHALL
  enter a fixed 24-hour confirmation window only after terminal progress delivery
  is confirmed; an ACK SHALL additionally require durable run-control completion.
  An unfinalized snapshot SHALL NOT enter expiry. Expiry SHALL atomically perform
  any still-pending requeue and remove the finalized settlement in batches of at
  most 256, while a later valid token confirmation SHALL remain idempotently
  successful. An acknowledgement for a lease already requeued by legacy NAK or
  expiry SHALL be rejected.
* A rich terminal acknowledgement or confirmation whose exact settlement the node
  no longer holds, or whose definition differs from the recorded one, SHALL be
  answered with `NotFound`. Lease loss to another session SHALL remain
  `FailedPrecondition`. The crawler SHALL discard its outbox row once on
  `NotFound` and SHALL keep retrying after `FailedPrecondition` or a transient
  failure.
* The node SHALL preserve every session-aware crawl-order lease, its stable-worker
  ownership, and its lease identity across deadline expiry and node restart.
  Startup SHALL requeue only expired deferred or legacy sessionless leases, and a
  reconnecting process with the same stable worker identity SHALL atomically adopt,
  renew, and receive its leases before new pending work. Each crawler data
  directory SHALL persist one stable worker identity, while each process SHALL
  create a new session identity. The node SHALL reject a concurrent live-session
  takeover before cancellation, adoption, or registry mutation and SHALL fence
  heartbeat, ingest, progress, and settlement mutations by the current worker,
  process session, and lease. Run-targeted controls SHALL survive an offline worker
  and be delivered after reconnect; worker-wide controls MAY remain live-only.
  Every crawler heartbeat RPC SHALL have a one-second client deadline. If an
  active lease is omitted, expires, or otherwise loses its local grant, the
  crawler SHALL cancel and reconnect its order stream so the same worker can
  adopt the parked lease without waiting for another transport failure. A
  frontier job that no longer has its exact local lease grant SHALL suspend only
  that lease-bound in-memory run, retain its checkpoint, and release its
  active-run admission. It SHALL NOT suspend a run already rebound to another
  confirmed lease. An
  ordinary delivery SHALL consume one session-scoped delivery credit after its
  durable claim. The node SHALL NOT claim or send the next order for that session
  until a successful heartbeat renews the current lease or a successful
  session-authorized disposition proves receipt of and completes that exact
  lease. The current crawler SHALL confirm an ordinary lease before decoding its
  payload and SHALL reconnect if settlement of an undecodable payload fails. The
  node SHALL hold neither a database transaction nor a worker-session registry
  lock while awaiting confirmation. The node SHALL wait for one confirmation for
  at most the lease time-to-live. When that time expires, the node SHALL end the
  order stream with gRPC status `ABORTED`, so that the crawler reconnects and the
  node adopts the same leases again.
* One crawler order-stream attempt SHALL carry its own cancellation through
  decoding, lease confirmation, and delivery to local active-run admission. A
  node-reported process-session loss SHALL interrupt a confirmed delivery blocked
  at that admission boundary, terminate the obsolete attempt, and allow the live
  crawler to open a replacement stream that adopts its durable leases. A
  confirmed delivery SHALL wait at that admission boundary for at most the lease
  time-to-live from the latest heartbeat. Then the crawler SHALL terminate the
  attempt and open a replacement stream. A crawler
  process restart SHALL retain its checkpoint-backed worker identity, create a
  replacement process session, and adopt the same worker's unfinished leases.
* One worker session SHALL retain at most 1,024 active leases. The first recovery
  frame SHALL declare the complete adopted-session lease manifest exactly once.
  The node SHALL partition that manifest into ordered recovery batches of at most
  16 and SHALL send no remainder of a batch until a successful targeted heartbeat
  renews exactly every lease in that batch. The crawler SHALL retain the declared
  manifest independently of current batch payloads, accept every later batch as a
  nonrepeating subset, reject undeclared or repeated leases, require exact manifest
  completion before ordinary streaming, and retain no complete recovery set of
  order payloads. An ordinary frame SHALL close the recovery prefix permanently
  for that stream.
* A current heartbeat SHALL carry optional presence that distinguishes delivery
  confirmation from lease keepalive. Explicit false SHALL renew its submitted
  active set without releasing delivery credit. Explicit true SHALL release only
  an expected delivery whose renewed lease set matches exactly. A crawler SHALL
  treat a recovery batch as confirmed only when the heartbeat result renews every
  lease in that batch, and SHALL reconnect otherwise. An absent marker
  SHALL retain the legacy subset-confirmation rule for older crawlers. Periodic
  heartbeats SHALL continue to carry the complete active lease set with explicit
  false. A current crawler SHALL accept the older single-batch or unmarked replay
  shape up to the 1,024-lease contract ceiling, and an older node SHALL ignore the
  additive marker and manifest fields.
* When its crawl runtime is enabled, the node SHALL keep crawl orders, priority
  indexes, idempotency, leases, settlement history, controls, and terminal-run
  delivery state in one atomic bbolt database at
  `${YAGO_DATA_DIR}/crawlbroker.db`. The file SHALL be separate from the main
  sharded vault and SHALL NOT count toward `YAGO_STORAGE_QUOTA` or participate
  in main-vault eviction or compaction. The node SHALL expose a live, separately
  configurable soft physical admission boundary for that file, defaulting to
  4 GiB, with zero disabling the boundary. At or above the boundary, fresh order
  enqueue SHALL fail while migration, ingest, lifecycle, recovery, and settlement
  writes remain admitted through the underlying filesystem-pressure policy.
* Crawl-broker startup SHALL rebuild an in-memory active-lease catalog from the
  durable lease bucket. Capacity checks SHALL use an O(1) worker/session lookup,
  and committed claim, adoption, settlement, defer, and requeue transitions SHALL
  update the catalog while the durable bucket remains authoritative across
  restart.
* The dedicated bbolt engine SHALL serialize write admission. An RPC waiting for
  writer admission SHALL stop when its context ends, and an admitted write SHALL
  check cancellation before its transaction callback and again before commit so
  cancelled work rolls back. When a contended writer leaves, the concurrent
  writers that wait at that moment SHALL get one turn before the next contended
  writer enters, and the two writer classes SHALL NOT hold the admission
  together. Provisioning that has no request context MAY wait
  unboundedly. Read transactions retain their existing behavior.
* The first dedicated-state startup SHALL retain-migrate one frozen version-1
  bucket set from the legacy node vault before listeners open. It SHALL copy at
  most 256 ordered rows per target transaction, commit each migration cursor
  atomically with its page, verify source and target fingerprints, and commit a
  marker bound to the migration version and bucket set. An interrupted migration
  SHALL resume; a conflicting row, fingerprint mismatch, or marker mismatch
  SHALL fail startup. An absent source bucket SHALL be treated as empty without
  provisioning or otherwise mutating the source, and an engine that cannot
  report bucket presence SHALL fail closed. The source SHALL remain unchanged
  after cutover. The migration SHALL copy, not claim to repair, any historically
  inconsistent legacy state.
* A completed dedicated migration SHALL make `crawlbroker.db` authoritative for
  later current starts. Operators SHALL NOT delete only that file or downgrade
  in place: either action can read the retained stale cutover rows and resurrect
  settled work. Rollback requires a coordinated stopped backup of the complete
  node and crawler data with matching older binaries. Opening the dedicated file
  SHALL wait no more than five seconds for its exclusive lock. A graceful node
  stop SHALL close the broker before the file; after a crash, restart SHALL expose
  only committed bbolt transactions. Pending and deferred work, controls,
  settlement history, and session-aware leases SHALL retain their existing
  restart rules. Creating a missing or zero-length dedicated file SHALL reserve
  bounded initialization headroom through a fresh serialized pressure check; a
  valid existing file SHALL remain openable under pressure for recovery.
* The node SHALL expose dedicated crawler-state live-use and allocated-file
  gauges as `crawl_broker_state_used_bytes` and
  `crawl_broker_state_file_bytes`. The allocated size MAY remain above live use
  after deletions.
* Before exposing work for dispatch, the crawler SHALL persist the complete ordered
  seed manifest and admission cursor, exact normalized visited set, ordered
  outstanding pages, per-host admission and pace state, controls, run completion,
  redirect ownership, per-page ingest observation identity, and terminal
  settlement outbox. A process restart SHALL resume that state without fetching a
  committed page again or reparsing a completely published seed manifest.
* The crawler SHALL expose a soft physical boundary for
  `${YAGO_DATA_DIR}/crawler/frontier-v1.db`, defaulting to 4 GiB, with zero
  disabling it. A current node SHALL carry the authoritative live value in
  optional crawler runtime-policy field 18, `frontier_state_max_bytes`; omission
  by an older policy-capable node SHALL preserve the crawler's current value.
  A current node SHALL also include explicit crawler storage-reserve and
  hysteresis values in optional startup runtime-policy fields 19 and 20,
  including zero. A current crawler SHALL apply those values before checkpoint
  maintenance and storage-gate construction. The startup policy read SHALL wait
  for connection readiness within the existing connect timeout and caller
  cancellation boundary. Omission by an older node SHALL
  preserve the crawler's environment bootstrap; later live changes SHALL
  continue through heartbeat storage-policy fields.
  At or above the boundary, a fresh order SHALL wait before expansion and SHALL
  resume after a live increase or disable. An order admitted while below the
  boundary SHALL complete its committed seed manifest even when that write
  crosses the boundary. New discovered-link mutation batches SHALL be refused,
  while existing dispatch, recovery, lifecycle, and terminal settlement remain
  available. The state file SHALL be inspected no more than once for each fresh
  order admission attempt or discovered-link mutation batch, not once per
  candidate.
* On startup, each enabled crawl-state boundary SHALL trigger a read-only-source
  bbolt copy compaction when the physical file size is equal to or greater than
  its configured value, or when the physical file size is at least 64 MiB and a
  measured read-only free-page count shows at least half the file free. A
  measurement failure SHALL fall back to the size trigger only. Before stale-copy cleanup, the process SHALL acquire a
  persistent path-stable sidecar lease and SHALL hold it through compaction,
  atomic replacement, directory sync, final inspection, and successful exclusive
  open of the authoritative database inode. The target SHALL use private file
  mode, SHALL be synced and closed before atomic replacement, and the containing
  directory SHALL be synced after replacement. Inside the shared serialized
  storage-maintenance gate, the process SHALL remeasure the actual source size,
  require that amount as temporary headroom, and retain maintenance admission
  through the complete copy. A failure before replacement SHALL
  leave the original authoritative and SHALL be a recoverable warning; a
  directory-sync or final-inspection failure after replacement SHALL identify the
  copy as installed with a durability warning. Lease acquisition or release
  failure SHALL fail startup. The boundary SHALL NOT be described as a filesystem
  quota.
* A newly admitted run SHALL publish one running-state report with the immutable
  seeded queue depth before terminal settlement can publish a finished or
  cancelled state. Periodic running reports SHALL use the live pending depth and
  SHALL NOT follow a terminal report.
* Persistent crawl checkpoints SHALL provide bounded recovery as a required
  capability. Production checkpoint recovery SHALL materialize at most 256 persisted pages per
  active run, refill only the unused portion of that live window after it drops
  below 128 pages, and query exact persisted visited, host-retirement, host-total,
  and run-total state in candidate batches instead of loading those sets. Every
  committed seed or discovered-page admission SHALL extend the durable recovery
  boundary by its exact accepted count and enter the same cursor. Only scalar
  in-memory totals SHALL advance before the admission commit; accepted pages SHALL
  NOT enter resident visited, redirect, host, ready, or pending maps directly. An
  unfinished seed manifest SHALL use the same bounded producer. Completion,
  cancellation, and host retirement SHALL evict cold resident state. The
  completion count SHALL include unloaded pages, and checkpoint reads SHALL occur
  outside the global frontier mutex.
* A discovered child SHALL become durable before its parent page is completed.
  Graceful shutdown SHALL retain unfinished frontier state until the replayed run
  reaches a successful terminal acknowledgement or explicit cancellation.
* The crawler SHALL reject seed and redirect identity URLs longer than 2,048
  bytes before artifact construction and SHALL drop overlong referenced URL
  elements rather than truncate them into different identities.
* The crawler SHALL carry sitemap `lastmod` values as recrawl scheduling hints.
* The node SHALL NOT publish a due recrawl order for a URL while an earlier
  crawl order for that URL is pending or leased. The URL SHALL become due again
  after its recrawl interval. Completion, terminal failure, cancellation, or
  queue clearing of the earlier order SHALL NOT block a later recrawl.
* The node SHALL increase a successful unchanged fetch interval by half. It
  SHALL keep that interval between the profile interval and eight times that
  interval. Growth SHALL stop at 365 days. A profile interval above 365 days
  SHALL stay unchanged. A changed fetch SHALL reset it to the profile interval.
  Sitemap and HTTP modification hints MAY schedule an earlier fetch. A full fetch SHALL use its document fetch time for the next due time.
* Each schedule SHALL keep the latest observation time and ID. A full fetch and
  a validator bind or clear SHALL order observations by time, then by ID. An
  older or equal full fetch SHALL NOT change the schedule. An older bind or clear
  SHALL NOT change it. An equal bind or clear MAY change the binding. An HTTP
  304 for an enabled profile SHALL compare the observation time only. A 304 at
  the stored time SHALL be confirmed without changing the schedule or watermark.
  A 304 before that time SHALL be refused. A legacy schedule without a watermark
  SHALL use the observation time of its validator binding with an empty ID. A
  legacy schedule without a watermark or binding SHALL accept an observation.
  The node SHALL use the fetch time when an observation time is
  absent. It SHALL use the encoded batch identity when an observation ID is
  absent.
* After the node records a not-modified observation, it SHALL also store it in
  the URL observation history. It SHALL update the requested and the target
  history of that URL separately, and only when the observation time is later
  than the stored time. An older full fetch or removal of that URL SHALL then
  change nothing. A full fetch at the same time with a lower ID SHALL also
  change nothing. Nothing includes the stored document, postings, URL metadata,
  schedule, and validators. A history write failure SHALL ask the crawler to
  retry and SHALL NOT stop other ingest. Until the retry succeeds, an older
  full fetch or removal MAY apply.
* A disabled profile SHALL delete its schedule regardless of observation order.
  This includes an older observation from a lease with recrawl disabled. An
  older enabled full fetch of the same URL SHALL NOT recreate it after the
  disabled observation is in the URL observation history. An older enabled full
  fetch of a redirect target MAY create a schedule for that target. A failed
  history write MAY also let an older enabled full fetch recreate the schedule.
  A later accepted disabled observation SHALL delete it. Until then, the sweeper
  MAY publish a recrawl order with the current disabled profile.
* The node SHALL keep valid `ETag` and `Last-Modified` validators of an ordinary
  full fetch only after it stores the document. The recrawl schedule SHALL keep
  the validators and the document revision: content hash, extraction generation,
  and fetch time. A newer stored full fetch SHALL replace or clear them. A refused
  or failed ingest SHALL leave them unchanged. A page without a recrawl schedule
  SHALL keep none. A current redirected fetch SHALL clear the validator binding
  of its redirect source. The node SHALL write the schedule and the validator
  binding of a full fetch in one storage transaction. When that write fails, the
  node SHALL clear the earlier validator binding of that URL. The clear SHALL NOT
  change the watermark, and it SHALL NOT apply to an older observation. A failed
  clear MAY leave the earlier binding.
* A due recrawl order SHALL carry a conditional fetch only while the stored
  document is present, has the current extraction generation, and has the kept
  revision. Every other due order, including one whose lookup fails, SHALL be
  unconditional.
* The node SHALL record a not-modified observation only from a current lease and
  an owned crawl profile, only when the page's schedule keeps validators for the
  same profile, the echoed revision matches the kept revision and the stored
  document, and the observation is not older than the page's last recorded
  observation. A matching not-modified observation for a disabled profile SHALL
  delete the schedule regardless of its observation time.
  Recording a newer observation SHALL, in one storage transaction, set the
  page's next due time from the observation time and any sitemap `lastmod` hint
  and keep newer valid validators. It SHALL increase the learned interval by
  half within the limits above. Without a crawl profile, it SHALL keep the learned interval. A
  confirmed replay SHALL change neither. Recording SHALL NOT change the stored
  document, its timestamps, its full-text entry, its postings, or its URL
  metadata. A URL observation history write failure SHALL ask the crawler to
  retry.
* The node SHALL set `not_modified_recorded` only after that record is
  committed. While no newer observation has been recorded, a replayed
  observation with the same revision and observation time SHALL be confirmed
  again without a second change, even when its observation ID is new.
  If that observation removed the schedule because recrawling is off, the node
  SHALL acknowledge a replay without `not_modified_recorded`. The crawler SHALL
  then make one unconditional fetch. The node SHALL acknowledge every other
  valid observation without the flag. A storage failure SHALL ask the crawler
  to retry. The node SHALL refuse a stale lease or replaced session.
* Kept validators and the observation watermark SHALL be additive fields of the
  stored schedule record. A record without them SHALL encode as before. A
  v0.0.75 or earlier node reads a record with validators as an unconditional
  recrawl. A v0.0.76 to v0.0.85 node reads the validators and ignores the
  watermark. A write by such a node drops the watermark. After an upgrade, the
  node SHALL use the binding time as the watermark of such a record.
* The node SHALL count a conditional fetch only after its due recrawl order is
  published, and SHALL count each not-modified observation once as recorded or
  refused; an observation whose recording fails SHALL count only as a deferral.
  The crawler SHALL count each full fetch it starts because the node did not
  record its not-modified observation. These counters SHALL carry no URL label.

The wire rules that carry these validators and the not-modified observation are
stated in the [conditional recrawl section of the contract README](../yagocrawlcontract/README.md#conditional-recrawl),
where the rollback that needs no drain also lives.

# YagoRank

YagoRank is the ranking pipeline used by local and federated search. It runs in
the `yago-node` process, uses Go code and persisted model data only, and does not
require a GPU, an external API, a sidecar, a native model runtime, or a separate
training binary. YaCy RWI remains the peer exchange format and is not changed by
ranking.

## Serving pipeline

Serving, local explanation, and training share the bounded local retrieval, RM3,
and lexical-evidence stages. Global explanation shares the production local,
peer, web, recovery, analyzer-evidence, and fusion path, then invokes the same
bounded learned and final ranking stages without creating a paging session,
remote-index write, or crawl seed. Every search follows these stages:

1. Build a candidate window from strict all-term fielded BM25. Queries with at
   least three distinct terms also run a relaxed branch requiring the ceiling of
   60% term coverage; strict matches always precede relaxed-only matches after
   reciprocal-rank fusion and before stored documents are inspected. A
   relaxed-only match is kept only when one bounded passage of a single field
   shows that coverage exactly, counting at most three terms, so a long
   natural-language query still returns documents that discuss its terms
   together. A mixed
   alphanumeric identifier remains a mandatory exact clause in that relaxed
   branch and must occur inside the accepted exact-surface passage. Web rows must
   show the same identifier exactly in their visible title, snippet, or URL
   before their term-coverage quorum is evaluated. Bounded RM3 feedback uses at most five distinct
   documents, 256 tokens per document, and three expansion terms that occur in
   at least two feedback documents and does not reduce either branch's term-coverage rule.
   Final lexical ranking requests capped stored positions for its leading local
   window and uses them when available. Immediately before that ranking pass,
   up to the first 500 peer, web, and legacy-RWI rows without authoritative
   evidence are analyzed over bounded visible title, snippet, and decoded-URL
   text while the request context remains live. A
   compatible language hint selects the registered analyzer; otherwise the
   row's dominant script selects it. The analyzer publishes positions under at
   most 32 raw query requirements, with 64 positions per field and requirement,
   and at most 128 validated snippet spans. Local results also retain
   at most 128 absolute stored-body spans from the same bounded evidence pass,
   and a local cached-copy link with body evidence addresses an analyzer-backed
   passage through `/cached` with `u`, `analyzer`, repeated `terms`, `start`, and
   `end`. The byte offsets anchor an exact valid UTF-8 range of at most 8 KiB;
   the cached surface adds at most 256 source runes on each available side,
   returns at most 2,048 runes overall, and reports analyzer spans relative to
   that returned text. Local HTML snippets mark
   authoritative offsets produced by the result's indexed language analyzer;
   peer, web, and legacy-RWI snippets use their selected visible-text analyzer.
   Empty analyzer evidence remains authoritative. Invalid or empty visible text,
   unavailable analyzer infrastructure, and rows not completed before
   cancellation or deadline retain the structural visible-text fallback. The
   peer profile scorer prepares title and decoded-URL tokens once per row; web
   URLs remain admission evidence. Explain and `near` requests use the same
   bounded position path.
2. Merge local and YaCy peer lists deterministically. A peer contributes one
   list regardless of response timing. Persistent peer reliability adjusts its
   RRF contribution, while IPv4 `/24` and IPv6 `/48` influence caps limit a
   network group's aggregate effect. Search reads an immutable in-memory
   reputation snapshot; a bounded worker persists observations and refreshes
   that snapshot after writes and every five minutes outside the request path.
   It retries one monotonic batch with capped backoff until persistence or
   shutdown, reconciles a superseded sequence, stops admission before draining,
   and gives concurrent shutdown callers one bounded completion point. A failed
   refresh keeps the last good snapshot. Unresolved hostname peers share one
   conservative influence group.
3. Attach an immutable 33-signal evidence vector to each candidate. A presence
   mask distinguishes an observed zero from missing evidence. A local projection
   does not establish full-document coverage or proximity. Its partial text can
   affect the lexical fallback key but does not become known model evidence.
   Reciprocal-rank and origin fusion keep text signals with the selected
   payload. Other source and reputation signals can combine. Near-copy cluster
   members still share text evidence as an approximation.
4. Apply the active learned model to at most the first 100 fused candidates,
   regardless of local, peer, or web provenance. Serving uses neutral handling
   for missing values in both model families, including legacy snapshots. An
   explanation marks missing values as unknown. A node without an active model
   keeps the lexical ranking path. Learned inference causes no additional
   provider request or candidate over-fetch.
5. Apply safety policy, persistent content-cluster consolidation, MMR, host
   crowding, requested date ordering, and paging once. Similar unclustered
   results are not deleted.

Index-cache identity covers every request field and ranking weight. Its
byte-aware LRU retains at most 256 entries and 16 MiB, deep-clones owned payloads,
and clears stale generations immediately after an index mutation. Paging
sessions structurally include every result- or policy-affecting request field
except offset and limit; their byte-aware LRU retains at most 128 sessions and
32 MiB. Both caches serve an oversized result once without retaining it. Cached
strings, facets, maps, positions, and media values in the index cache are deeply
detached before retention and delivery. Paging sessions receive the final
ranking payload: snippet and body spans are detached and retained, while
ranking-only field positions are discarded. Disk post-filters and facets
traverse matching documents with a bounded identifier cursor and retain only a
bounded score top-k, so an
eligible tail and counts beyond 1,000 matches remain visible without unbounded
memory. Candidate-only disk scans can read a size-bounded projection instead of
full document bodies. The evidence pass inspects the first 30 local candidates
in groups of ten. If fewer than ten rows are proven and relaxed candidates
remain, it can inspect further groups up to 50. The request context can stop
inspection earlier. The node keeps proven rows and safe strict tail rows. It
does not admit unproven relaxed rows. Required phrases and literals are checked
before this evidence pass. The total and facet groups count only the admitted
rows. They are exact only when the pass examined every relaxed match. Otherwise
the total is a lower bound and the facet groups are absent. The pass can also
refuse a strict row, because its page changed after the index entry. The total
then excludes this row and becomes a lower bound without facet groups. A pass
that ends early keeps the unexamined strict rows and gives the same relation.

The lexical pass ranks at most 50 fused candidates. A local candidate without
stored evidence uses the larger of its normalized retrieval key and its
visible-text blend. This fallback floor does not fall below that retrieval key.
It is not a lower bound on full-document proximity. It does not preserve every
measured and unmeasured pair's order. A later page read can add a snippet, but
it does not change the completed ranking.

When the evidence pass completes the local pool and positions were requested,
it also applies the existing proximity rescore. A larger evidence depth makes
more small pools eligible for that rescore. A complete scan has a five-second
internal deadline, a 100,000-hit cap, and a 256-hit page cap. Bleve locations
remain disabled. Position maps come from the capped stored-document evidence
pass. Deadline, cap, incomplete page, and partial-shard conditions fail honestly
instead of returning truncated counts. The scan keeps one consistent index view,
so indexing can wait behind work bounded by both controls.

## Candidate evidence

The learned feature catalog is fixed and versioned. It includes:

- strict, relaxed, feedback, local, remote, and fused retrieval scores and ranks;
- title, heading, trusted inbound-anchor, URL, and body evidence;
- term coverage plus ordered, unordered, original-query-gap, and whole-document
  proximity;
- signed content quality, spam risk, text-shape measures, and missingness;
- publication-date confidence and multi-timescale freshness;
- registrable-domain authority and authority confidence;
- URL prior, source count, peer support, and peer reputation.

Publication and modification dates come from structured page metadata, HTTP
headers, or sitemap evidence with source confidence. First-seen and actual
content-change timestamps are stored separately. Fetch time is never presented
as publication time, future dates are rejected, and an unchanged recrawl cannot
refresh a page's rank.

Inbound anchors are replaced atomically when a source page is recrawled. A
target page picks up new anchor text through a background refresh that runs
every ten seconds and re-indexes the page once for all sources that changed in
the meantime. Links marked `nofollow`, `ugc`, or `sponsored` do not contribute ranking anchor
text or authority. Internal links do not contribute authority. Each page supplies
at most one vote for each target registrable domain. Each source domain supplies
at most eight page votes to a target domain. Full-confidence votes have priority
over weak votes at this limit. Earlier versions selected the eight pages by hash,
so mixed-confidence edges can have different weights after an upgrade. Edge
weight is the base-two logarithm of one plus the confidence sum.

Authority, spelling, optional swarm morphology, and YaCy host links share one
paced background pass. The pass reads documents in order, not at one point in
time. Writes can occur between pages. A write during the pass causes another
pass at the next interval. A due pass skips an unchanged corpus. The first due
pass after node start always scans. A failed or canceled pass does not count as a
successful pass. Trust changes read the saved graph and do not normally rescan documents.
If the graph cannot be read, the next due pass scans the corpus again.
Search requests read the published authority table without graph calculation.

The graph admits at most 16,384 registrable targets per page, 2,000,000 domains,
32,000,000 page votes, and 8,000,000 edges. Internal, invalid, and repeated links
do not use the page-target limit. The graph selects target domains in lexical
order. It admits domains and votes in corpus scan order. It retains
edges in ascending assigned source and target identifier order. Each identifier
follows first admission in scan order. These rules are deterministic for the
same scan order. The graph discards domains that have no retained edge. A limit
does not stop the other signals. One warning reports `pageTargets`,
`domainVotes`, `votes`, and `edges`. Page targets count rejected or displaced
occurrences. Domain votes and votes count
rejected page votes. Edges count rejected distinct domain edges. Repeated
discarded targets can increase the page-target count more than once.

Sorted graph runs use bounded chunks in the vault. The authority table and graph
use separate chunks and an atomic checkpoint pointer. The in-memory table stores
sorted domain names and compact offsets. It does not retain the graph. Search
uses binary search and distinguishes an unknown domain from known zero evidence.
A trust change writes a new authority generation and reuses graph chunks. Old
chunks are removed after publication. A cleanup failure logs a warning. A later
publication retries cleanup. A refresh and a trust change need more memory for a
short time. In a synthetic test with 2,000,000 domains and 1,000,000 edges, the
table used 80 MB. The process peak was 904 MB. The peak decreases with
fewer domains. The YaCy host-link snapshot is separate. It retains
at most 4,096 target hosts, 64 sources per target, and 32,768 references.

The node loads the latest valid checkpoint before search listeners open. A
checkpoint less than ten minutes old delays the first scan until its due time.
An older or future-dated checkpoint starts a replacement scan immediately.
Missing morphology or host links also starts an immediate scan. Version 1
checkpoints load without migration. The next complete pass writes version 2.
Version 2 requires ordered, unique domain names and valid graph and authority
slots. The node refuses a corrupt checkpoint and rebuilds it. Version 0.0.101
refuses version 2 and rebuilds its older sampled checkpoint from the corpus. The
first rollback scan can take time. If checkpoint persistence
fails, the node logs a warning and keeps the new signals in memory. The next
due pass retries persistence even when the corpus has not changed. A restart
loads the previous durable checkpoint or rebuilds it.

TrustRank teleport seeds are an operator policy stored in the node vault. The
default policy is empty; operators can select a blend in `[0,1]` and at most 256
canonical domain names or IP literals. A policy change refreshes domain
authority immediately rather than waiting for the periodic refresh.
Admin deletion, quota eviction, redirect purge, and crawl tombstones share one
lineage cleanup that removes the source's anchors and cluster membership, then
refreshes any surviving representative in storage and search.

The redirect purge reads the stored corpus in batches of at most 100 documents.
It releases the scan admission between batches. It keeps a versioned checkpoint
in the node vault and records its position every 10 batches. A complete pass
without a failed removal records completion for the current rule. Later boots
skip the scan until the rule changes. An interrupted pass resumes from the last
recorded position. A failed removal keeps the earlier position, so the next
boot tries that document again. A failed corpus read clears the position, and
the next boot starts a new pass.

Content quality is computed during ingest as signed evidence in `[-1,1]`.
Unknown, short, or unsupported-script evidence is neutral. It never receives a
maximum-quality bonus.

Exact content identity is assigned before near-duplicate clustering. Near
duplicates use bounded shingles, SimHash LSH candidates, and Jaccard
confirmation. Every URL remains stored; the final list selects a deterministic
representative by canonical declaration, quality, authority, and URL order.
The committed canonical document, including merged lifecycle dates and inbound
anchors, is the exact value sent to clustering and the search index.

Published URL fingerprints are the point-repair source for derived cluster
membership. Fingerprints remain in the existing JSON format.
Reads do not rewrite stored fingerprints.
When a later replacement or lineage deletion finds the projection missing or not
listing that URL, the ordinary durable transition restores or
clears the affected membership under the existing reservations. Healthy ingest
and search perform no cluster-wide repair scan; until the URL is touched, an
incomplete projection remains absent from cluster lookup and candidate matching.

## Learned models

Two pure-Go model families are available:

- signed linear LambdaRank with robust per-query normalization, NDCG-weighted
  pair gradients, regularization, top-k constraints, and feature-sign bounds;
- histogram LambdaMART with at most 64 trees, depth 4, 32 bins, Newton leaf
  values, monotonic constraints, and feature-interaction allowlists.

The linear model is the preferred low-data model. Histogram LambdaMART is useful
only when the judgment set is large and representative enough to pass held-out
promotion. Coordinate ascent over the visible field/prior weights remains an
operator preview and a small-data fallback.

Newly trained snapshots use `yago-linear-lambdarank-v2` or
`yago-histogram-lambdamart-v2`. Robust centers, scales, and histogram thresholds
use observed values only. A missing histogram split terminates that tree with a
zero contribution instead of choosing a branch. A loaded `v1` snapshot remains
readable and reserializes in its original format. Direct legacy model evaluation
retains its zero-imputation and tree-routing contract. Serving, explanation,
and promotion use a neutral-policy copy for missing values in every snapshot.
This policy applies to all missing features, not only text. A model trained with
the earlier zero-filled evidence can change its order. Retrain it and evaluate
the proposal against the incumbent before promotion.

Production histogram training defaults to 64 trees, depth 4, and 32 bins. Each
tree is restricted to one named allowlist: candidate retrieval, field and term
dependence, content quality, temporal authority, federation support, or a small
cross-family relevance-quality set. A tree can use multiple features from its
selected family, preserving bounded, inspectable interactions.

Federated serving evaluates the bounded fused top window across local, peer, and
web provenance. The fixed feature catalog already includes local and remote
ranks, source support, and peer reputation, while absent evidence stays missing
instead of becoming an invented numeric value. Each selected document inherits
the bounded pre-model relevance of its destination slot for final MMR diversity,
so an arbitrary raw model scale cannot compete with the unscored tail.

The vault stores the active revision and eight rollback revisions. Status and
snapshot are read as one atomic catalog view. Promotion uses compare-and-swap
activation, so a model cannot replace an incumbent that changed during training.
Rollback is atomic, and the active model is restored on restart.

## Evaluation and promotion

Training accepts at most 1,000 queries and requests 100 local candidates per
query. It applies the current denylist and the same visible and lexical evidence
stages as serving. A denylist change applies to the next retrieval without a
restart. The first 100 rows are eligible for learned scoring. Training creates
preference pairs only between explicitly judged clusters. An explicit grade of
zero is a judgment. An absent grade is not a negative judgment. Candidate
enumeration and pairwise gradients observe request cancellation. Query clusters
stay together across deterministic train, development, and test partitions. A
chronological holdout is supported when dates are present. The limits are
200,000 pooled results, 100,000 model examples, and 1,000,000 preference pairs.

The lexical baseline, active incumbent, and proposal use the same local pools.
They use the serving prediction and final-ranking path. This path applies domain
constraints, cluster consolidation, MMR, site crowding, and date ordering. The
first-page pool has 100 candidates. The final window retains 50 results and one
lookahead result. Top-10 metrics and rerank latency use this window. An equal
learned score preserves the incoming order. A proposal must beat both lexical
ranking and the incumbent.

Each held-out query also has a separately retrieved pool of at most 200
candidates. Recall@100, Recall@200, navigational MRR, and unsafe and spam counts
use the ranked deep pool. This pool can have a different first-page order. It
does not represent the served first page. A complete short or empty retrieval
is valid. An incomplete retrieval refuses the proposal. Each deep pool is
released after all comparison arms rank it.

The report also includes NDCG@10, ERR@10, alpha-NDCG, intent coverage,
duplicate-cluster rate, registrable-domain coverage, and discounted top-10
exposure. Relevance metrics assign zero gain to unjudged rows and retain their
positions. The `judged_share_at_10` field reports the mean share of returned
top-10 rows with an explicit judgment. An empty result list has a judged share
of zero. Peer bytes and timeouts are null when not measured. Local evaluation
does not measure those values. It does not measure public recovery. When exact
local retrieval is empty, evaluation reports an empty pool. Serving can return
recovered local, peer, or web results. Fixed-pool comparisons do not measure
retrieval loss or peer and web retrieval quality. A frozen mixed-source replay is
a separate measurement.

A proposal is promoted only when all gates pass:

- held-out relative NDCG gain is at least 2%;
- at least 20 independent held-out query clusters are present;
- the query-cluster paired-bootstrap interval at 95% confidence does not cross
  zero;
- Recall@100/200, discounted top-10 safety/spam exposure, and named query slices
  do not regress;
- p95 rerank wall latency does not regress beyond its configured evaluation
  policy;
- peer traffic and timeout gates pass when both compared arms measured those
  resources, and otherwise remain explicitly unavailable.

A rejected proposal is returned with its metrics and reasons but is not
activated.

## Click evidence

Click capture is off by default. When enabled, the result page creates a
short-lived HMAC-SHA256 impression token containing the normalized query, model
assignment, ordered result identities, positions, propensities, expiry, and a
random nonce. The click endpoint accepts only a URL and position present in that
signed impression. The request path waits at most 50 milliseconds for preparation
and persistence, with at most four context-insensitive tasks retained. Capacity,
a planning timeout, or a persistence error returned within the budget preserves
the original order without capture metadata. Persistence pending at the deadline
continues independently in its retained task slot until it returns. Node shutdown
joins every admitted impression task before closing storage. Replays and clicks
per impression are bounded. A click waits for the matching in-flight impression
commit before validation. An emitted token whose commit fails remains rejected
until its expiry, and the bounded failure registry stops issuing new impressions
at capacity instead of attributing the click to older aggregate evidence.

When an active learned revision has a comparable lexical order, a successfully
prepared impression team-draft interleaves that revision with the lexical
baseline. A successful persistence commit stores aggregate impression and click
credit for the two revisions. Team-draft evidence is an online comparison only and is never
converted into relevance labels. Without a comparable active revision, adjacent
FairPairs randomization measures exposure at propensity `0.5`.

Implicit judgments come only from FairPairs winners whose 95% Wilson interval
excludes an even click split after the configured minimum impressions and
clicks. Legacy pointwise click aggregates are readable for migration but do not
become qrels. Curated qrels replace implicit evidence for the same query.

## Safety model

Safe search first uses blocking structured labels from page metadata. Adult and
RTA ratings or `isFamilyFriendly=false` classify a page as explicit. A positive
publisher `isFamilyFriendly=true` claim is not trusted as general evidence and
does not bypass the optional pure-Go signed Unicode character n-gram logistic
classifier. Training accepts at most 256 labeled documents and 8,192 runes per
document. The model is versioned, persisted, and rollback-capable. Training
labels are not retained.

Explicit results are removed when safe search is requested. Unknown peer and web
results are also removed. A web row fetched under the request's strongest
documented provider filter carries separate internal evidence and remains
eligible; the same evidence on a local or peer row is rejected. Unknown local
text results remain eligible, while unknown image results are removed. A stored
copy of a peer row keeps the peer rule: an unknown copy is removed. A copy that
an older version stored without its origin remains eligible until the node
downloads the page. Tavily image fields require classified general evidence when
`safe_search` and `include_images` are both enabled.

## Operator surfaces

The YagoRank console shows the active revision and model kind, rollback
availability, held-out gain and confidence, split sizes, and promotion reasons.
It can train the linear or histogram model, roll back one revision, and edit the
vault-backed trusted-domain list and TrustRank blend.

The Search Explain panel accepts local or global scope. Admin Search hands its
query and scope to this panel. Local scope retains custom profile previews;
global scope uses the active live profile and the normal 4.5-second interactive
budget. Explanation uses the first paging window before it returns ten rows.
The global explanation does not use the first-round swarm cache. Each row reports human-facing `local`, `peer`, or `web` provenance,
retrieval and final scores, field and raw evidence, reciprocal-rank branch
contributions, partial failures, learned feature contributions, and histogram
tree paths. The JSON request field `scope` defaults to `local`; `global` enables
the federated path. Custom request weights are local-only.

The same console edits all 13 operator-safe live lexical coefficients from one
catalog:

| Group | Coefficients |
| --- | --- |
| Field boosts | title, anchor text, headings, URL text, body |
| Bounded priors | host authority, freshness, content quality, short-URL prior |
| Term dependence | ordered proximity, unordered proximity |
| Final lexical reranking | lexical evidence blend, original-gap agreement |

The catalog owns defaults, ranges, persistence migration, cache identity,
coordinate-ascent tuning, and the console labels. A saved value is read for the
next search without a restart. The trusted-domain list and its authority blend
are a separate bounded policy, not a fourteenth ranking coefficient.

Candidate and evidence windows, exact and analyzer-equivalent confidence,
relaxed admission quorum, RM3 drift limits, source fusion, diversity, graph
damping, safety thresholds, and search deadlines are fixed algorithm or safety
policy. They are not operator weights. Learned feature weights are versioned
model state and change only through held-out promotion or rollback.

The admin JSON endpoints are:

| Endpoint | Method | Purpose |
| --- | --- | --- |
| `/api/admin/v1/search/ranking` | GET, POST | Read or replace lexical profile weights |
| `/api/admin/v1/search/ranking/tune` | POST | Preview coordinate-ascent weights |
| `/api/admin/v1/search/ranking/model` | GET | Read active model status and snapshot |
| `/api/admin/v1/search/ranking/model/train` | POST | Train, evaluate, and conditionally promote a model |
| `/api/admin/v1/search/ranking/model/rollback` | POST | Roll back the active ranking model |
| `/api/admin/v1/search/ranking/trust` | GET, PUT | Read or replace trusted domains and TrustRank blend |
| `/api/admin/v1/search/judgments` | GET, POST, DELETE | Manage curated qrels |
| `/api/admin/v1/search/explain` | POST | Inspect local or global retrieval/fusion, learned contributions, tree paths, and final ranks |
| `/api/admin/v1/search/safety/model` | GET | Read content-safety model status |
| `/api/admin/v1/search/safety/model/train` | POST | Train and activate a bounded safety model |
| `/api/admin/v1/search/safety/model/rollback` | POST | Roll back the safety model |

## Runtime limits

YagoRank has no runtime network dependency. Training and inference are in-process
and CPU-only. Candidate windows, documents, tokens, features, histogram bins,
tree count, depth, snapshots, click tokens, replay state, peers, and network-group
influence are bounded. Search remains functional with no learned or safety model.
Completed click-impression work returns its bounded admission slot before the
terminal outcome is visible; shutdown still waits for outcome delivery or
abandonment before closing ranking storage.

## Code map

| Concern | Location |
| --- | --- |
| Candidate retrieval and cache | `internal/searchindex`, `internal/searchlocal` |
| RM3, RRF, evidence, cluster policy, MMR | `internal/searchcore` |
| Learned inference and snapshots | `internal/learnedrank`, `internal/rankingmodel` |
| Linear LambdaRank and histogram LambdaMART | `internal/rankfit` |
| Held-out dataset and promotion | `internal/rankingtrain`, `internal/searcheval` |
| Click integrity and debiasing | `internal/clickcapture` |
| Dates, anchors, clusters, safety evidence | `internal/documentstore`, `internal/crawlresults` |
| Domain authority and peer reputation | `internal/hostrank`, `internal/peerreputation` |
| Admin runtime adapters | `internal/yagonode`, `internal/adminui` |

## Research basis

- [From RankNet to LambdaRank to LambdaMART](https://www.microsoft.com/en-us/research/publication/from-ranknet-to-lambdarank-to-lambdamart-an-overview/)
- [Query-level stability and generalization in learning to rank](https://www.microsoft.com/en-us/research/publication/query-level-stability-and-generalization-in-learning-to-rank/)
- [ILMART: Interpretable LambdaMART](https://arxiv.org/abs/2206.00473)
- [A Markov Random Field Model for Term Dependencies](https://doi.org/10.1145/1076034.1076115)
- [Reciprocal Rank Fusion](https://doi.org/10.1145/1571941.1572114)
- [NIST TREC relevance-model feedback](https://trec.nist.gov/pubs/trec17/papers/cmu.rf.rev.pdf)
- [Position-bias estimation for unbiased learning to rank](https://research.google/pubs/position-bias-estimation-for-unbiased-learning-to-rank-in-personal-search/)
- [Addressing trust bias for unbiased learning to rank](https://research.google/pubs/addressing-trust-bias-for-unbiased-learning-to-rank/)
- [Efficient online evaluation with interleaving](https://www.microsoft.com/en-us/research/wp-content/uploads/2016/02/fp041-schuthA.pdf)
- [TrustRank](https://www.vldb.org/conf/2004/RS15P3.PDF)
- [Detecting near-duplicates for web crawling](https://doi.org/10.1145/1242572.1242592)

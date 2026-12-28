# Search benchmark

The benchmark compares the public YaCy JSON search path on two node versions.
It uses a persistent local document store, a full-text index, recorded peers, and a
recorded web provider. It does not contact a peer or a web provider. It writes
one result row per query and scope. The comparison groups rows by scope, query
class, language, and label origin. Each scope and origin also has `all` class and
language groups. It never combines human and synthetic judgments.

The included synthetic set has 110 queries and 222 documents. Each of the 11
classes has ten queries. The classes are navigational, informational, technical,
short, rare, multilingual, misspelled, quoted, version, fresh, and filtered.
Synthetic labels are not human judgments. Do not use this set alone to approve a
ranking change. The fresh class grades only the newest bulletin as positive. It
measures whether the newest page comes first. Its recall does not measure whether
older pages are found. Human-label results are needed to assess relevance.

## Inputs and recorded sources

Keep external corpora and recorded answers outside the repository. A recorded
answer contains document URLs and peer snippet text. A result file contains
hashed identities and metric inputs, not query or document text. Treat all input
and output files as sensitive evaluation data.

Without input paths, the runner uses the included synthetic set. To use an
external set, give it two JSON Lines files. Each document line has `url`,
`language`, `title`, and `text`. It can also have `published_at`, `cluster`, and
`spam`. Each query line has `id`, `query`, `language`, `origin`, and `judgments`.
The origin must be `human`. The judgments object maps corpus URLs to binary
relevance grades. Each query needs at least one positive. The importer keeps
positive judgments and assigns the control split. It assigns informational to
each query and multilingual to each non-English query. It does not accept other
external classes. It refuses overlapping query content across splits, duplicate
identities, missing documents, and invalid input. The limits are 250,000
documents, 10,000 queries, and one MiB per line.

The URL hash assigns about 70% of the corpus to local storage. Peer 3 duplicates
local pages. The local pages use the fixed fetch time 2026-01-01 UTC. The runner
refuses publication dates after that time. The index receives the normalized
records from the document store. The remaining pages go to
the web partition or peers 1 and 2. Peer partitions can overlap. The recorder
applies the recording version's intake rule
and searches each partition for its top ten rows. It stores URLs and peer match
evidence. The web provider returns the stored passage as its snippet. One
recorded answer file must serve both versions. A missing query or corpus URL
stops the run.

Peer 4 exceeds the 25 ms peer limit. Peer 5 fails. These peers can cause
`lost_source` when a query contacts them. Some queries do not contact peers.
The peer timeout can increase swarm latency. An empty recorded web answer is an
empty HTML page. The provider parser reports that page as a lost source. It cannot
distinguish an honest empty web answer from an unavailable source. The runner
records whether the web answer was empty for each query. The comparison separates
source-loss shares for empty and nonempty recorded web answers. The runner
creates a new public assembly, peer search, and search cache per query and
scope. Peer health, peer cooldown, and the web-provider circuit start new for
each query. The page walk shares the query's cache. The runner does not model
persistent peer health or a persistent web-provider circuit.

The peer recording uses content words for evidence. In a stopword probe, both
versions sent the same content words for an ordinary query. For a query with a
one-character content word, the baseline sent that word and the candidate did
not. Recorded evidence ordinals can therefore differ from the request. The probe
did not measure the effect on returned evidence.

## Record, run, and compare

Run these commands from the node module directory. Use the same input files and
recorded answer file for both versions. Run both versions within one day. The
freshness score uses the host clock. Replace the paths with external paths. The
variables apply only to these test commands. They are not node settings. The
runner source must exist in both checkouts. A baseline can need an adapter for
version-specific search fields.

```sh
export GOMAXPROCS=4
export YAGO_SEARCH_BENCHMARK_CORPUS=/outside/corpus.jsonl
export YAGO_SEARCH_BENCHMARK_QUERIES=/outside/queries.jsonl
YAGO_SEARCH_BENCHMARK_RECORD=/outside/answers.json \
  go test -p 4 -count=1 -run '^TestSearchBenchmarkRecord$' ./internal/yagonode
YAGO_SEARCH_BENCHMARK_ANSWERS=/outside/answers.json \
YAGO_SEARCH_BENCHMARK_OUTPUT=/outside/baseline.json \
  go test -p 4 -count=1 -run '^TestSearchBenchmarkRun$' ./internal/yagonode
```

Run the next command in the candidate checkout with the same input variables.

```sh
YAGO_SEARCH_BENCHMARK_ANSWERS=/outside/answers.json \
YAGO_SEARCH_BENCHMARK_OUTPUT=/outside/candidate.json \
  go test -p 4 -count=1 -run '^TestSearchBenchmarkRun$' ./internal/yagonode
YAGO_SEARCH_BENCHMARK_BASELINE=/outside/baseline.json \
YAGO_SEARCH_BENCHMARK_CANDIDATE=/outside/candidate.json \
YAGO_SEARCH_BENCHMARK_COMPARISON=/outside/comparison.json \
  go test -p 4 -count=1 -run '^TestSearchBenchmarkCompare$' ./internal/yagonode
```

For the synthetic set, unset `YAGO_SEARCH_BENCHMARK_CORPUS` and
`YAGO_SEARCH_BENCHMARK_QUERIES` before recording and running. A normal test run
also records the synthetic answers in memory for the smoke test. Each row has a
UTC run date and one input identity. The identity is SHA-256 over the binary
SHA-256 values of the corpus, query, and recorded answer inputs, in that order.
For the synthetic set, the same fixture file supplies the corpus and query inputs.
When answers are recorded in memory, their compact JSON supplies the answer input.
The comparison refuses missing or invalid dates and input identities. It refuses
pairs with dates more than one calendar day apart or different input identities.
Adjacent UTC dates can span almost 48 hours. Keep the inputs unchanged during
each run. The date guard limits clock variation. It does not make the freshness
score independent of time.

The run output includes human judgment counts by class, missing counts, and shared
judged-document counts across splits. The comparison repeats those counts. It
refuses missing pairs and different query identities, evaluated judgments, web
flags, or summaries. If you combine blocks, assign the validated full-set summary
to each row first. Keep each block's date and input identity with its rows.

## Columns

All shares and relevance scores are fractions from zero to one. A null value
means that the denominator or a version-specific measurement is unavailable.
The first page contains at most ten rows. The page walk requests up to 100 rows.
The walk does not change first-page measurements.

| Column | Unit and denominator |
| --- | --- |
| `queries` | Count of requests in the group. |
| `judged_queries`, `recall_queries` | Count of queries with at least one assigned positive. |
| `navigational_queries` | Count of judged navigational queries. |
| `results_at_10`, `labeled_at_10` | Count of first-page rows and rows with corpus labels. |
| `intake_admitted`, `intake_total` | Count of assigned positives admitted by this version and total assigned positives. |
| `coverage` | Admitted assigned positives divided by assigned positives. |
| `ndcg_at_10` | Mean per-query normalized discounted cumulative gain on the first page. The ideal list uses all assigned positives. |
| `public_recall_at_100` | Mean per-query share of assigned positives found in the public page walk. |
| `navigational_mrr` | Mean reciprocal rank of the first positive on the first page for judged navigational queries. |
| `empty_share` | Empty first pages divided by all queries. |
| `failed_share` | Non-200 first requests or failed page walks divided by all queries. |
| `incomplete_empty_share` | HTTP 200 empty first pages with source loss or partial failure, divided by all queries. |
| `failure_names` | Counts of first-page partial failure source, stage, and cause names. |
| `walk_failed_share` | Failed page walks divided by all queries. |
| `partial_share`, `lower_bound_share` | Queries with each first-page flag divided by all queries. A baseline without the field reports null. |
| `lost_source_share`, `partial_failures_share` | Queries with a first-page source loss or partial failure divided by all queries. |
| `lost_source_share_recorded_web_empty`, `lost_source_share_recorded_web_nonempty` | Source-loss shares for each recorded web-answer group. |
| `recorded_web_empty_queries`, `recorded_web_nonempty_queries` | Query counts for each recorded web-answer group. |
| `duplicate_url_share_at_10` | Repeated URL rows divided by all first-page rows. |
| `duplicate_content_or_cluster_share_at_10` | Repeated content or cluster rows divided by labeled first-page rows. |
| `spam_share_at_10` | Synthetic rows labeled spam divided by labeled first-page rows. Human sets have no spam labels. |
| `latency_p50_ns`, `latency_p95_ns` | First-page wall time in nanoseconds at the 50th and 95th percentiles. |
| `document_reads_p95` | 95th percentile of first-page document reads. |
| `read_bytes_p95` | 95th percentile of first-page process disk read bytes from `/proc/self/io`. |
| `heap_in_use_p95_bytes` | 95th percentile of process heap in use after the first page, in bytes. |
| `vm_hwm_max_bytes` | Maximum process high-water resident memory after a first page, in bytes. |
| `ndcg_difference_95_percent`, `public_recall_difference_95_percent` | Paired candidate-minus-baseline percentile intervals from 10,000 query resamples. |
| `paired_judged_queries`, `paired_recall_queries` | Counts of paired queries in the relevance and recall intervals. |
| `pre_rerank_recall` | Not available. The runner does not expose a retrieval-stage list. |
| `spam_availability` | States whether synthetic spam labels are available. |

Local relevance denominators use judged positives assigned to local storage,
including positives refused at intake. Swarm and global use all judged positives.
A relevant cluster earns gain once. Its first returned page earns the cluster
grade. Later pages in that cluster earn no gain and count as duplicates.
Coverage is a separate hypothetical intake check for each version. Frozen peer
and web answers still reflect the recording version. They do not reflect the
candidate's hypothetical admission of remote pages. A non-200 request is an
empty measured failure. A failed walk gives zero recall. Index and document errors
other than context cancellation or a complete-search budget end stop the run. A
decode error also stops the run.

## Human judgments and limits

The local MIRACL development copy has 787 English and 1,247 Russian queries.
Of these, 705 English and 997 Russian queries have a positive judgment. The
importer accepts only those queries. They are natural informational questions
with human relevance judgments. Non-English queries also enter the multilingual
class. The copy does not provide judgments for the navigational, technical,
short, rare, misspelled, quoted, version, fresh, or
filtered classes in this importer. Each of those nine classes is short of the
500-query target by 500 human queries. The validator reports missing counts for
other supplied sets. The MIRACL passages are not full web pages. Judgments are
binary and incomplete. Unjudged results count as nonrelevant in these metrics.

Get MIRACL queries and judgments from
[the MIRACL dataset](https://huggingface.co/datasets/miracl/miracl). Get passages
from [the MIRACL corpus](https://huggingface.co/datasets/miracl/miracl-corpus).
The dataset lists Apache-2.0. The passages derive from Wikipedia and carry its
attribution and share-alike terms. Check the dataset and source licenses before
redistribution. Convert the chosen data to the JSON Lines format above. Do not
copy its queries, passages, or identifiers into the repository.

Each version computes content-quality evidence with its own intake analyzer.
The runner supplies that version's default ranking weights to the public search
assembly and local searcher. It does not model a changed operator ranking profile.
The synthetic and MIRACL corpora have no link evidence. The comparison does not
measure host authority (P1.6).

The synthetic set is small and the latency run is not isolated from other host
work. Its percentiles do not predict production latency. The page walk can
repeat results across pages. The intervals measure paired query variation, not
host-load uncertainty. They are not a production release gate.

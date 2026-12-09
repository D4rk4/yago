# Metrics

The node exposes Prometheus-format metrics at `GET /metrics` on the operations
listener (`YAGO_OPS_ADDR`), the same surface that hosts the admin console and the
health probes. Metrics are gathered from a single registry, so every collector
shares one scrape.

## Endpoint protection

`/metrics` is not on the operations listener's public allowlist (which is limited
to the health and readiness probes and the login/setup pages). It therefore
requires an authenticated admin request, exactly like the console: a scraper must
present an admin session cookie or an API key. Bind the operations listener to a
private interface or loopback (see [configuration.md](configuration.md)) so the
metrics and admin surfaces are not publicly reachable.

The endpoint can also be turned off entirely: `YAGO_METRICS_ENABLED` defaults to
`true`, and setting it to `false` unmounts `/metrics` so it returns 404 while the
collectors still run harmlessly in the background.

Existing Bleve indexes open before full segment consolidation or read-cache
loading. The node begins those tasks after binding its listeners. Structured
`bleve read segment consolidation` and `bleve read cache loading` log events show
their start and completion, including shard, segment, and byte totals where
available. Searches remain available while the page cache warms.

## Metric groups

The registry publishes:

- **Runtime and process** — Go heap, allocation, garbage-collection, goroutine,
  resident-memory, virtual-memory, CPU-time, file-descriptor, and process-start
  families from the official Prometheus Go and process collectors
  (`go_*`, `process_*`). These are the primary signals for memory-pressure and
  pre-OOM alerts.
- **HTTP requests** — per-endpoint request counts, latencies and error classes
  for the served surfaces.
- **Storage** — configured quota and bytes currently used
  (`storage_quota_bytes`, `storage_used_bytes`). These values are the main
  vault's soft target and logical live rows; they exclude Bleve, crawl state,
  allocated free pages, and temporary copies. Filesystem-pressure series expose
  available bytes, reserve, hysteresis, active pressure, measurement
  availability, rejected gate-managed growth, and measurement failures
  (`storage_filesystem_available_bytes`, `storage_reserved_free_bytes`,
  `storage_pressure_hysteresis_bytes`, `storage_pressure`,
  `storage_pressure_measurement_available`, `storage_growth_rejections_total`,
  `storage_pressure_measurement_failures_total`).
- **Crawler control storage** — live bbolt use and allocated database-file size
  for `${YAGO_DATA_DIR}/crawlbroker.db`
  (`crawl_broker_state_used_bytes`, `crawl_broker_state_file_bytes`). These
  collectors exist only while the node crawl runtime owns the dedicated file;
  a measurement failure reports `NaN`. The file is outside
  `YAGO_STORAGE_QUOTA`, main-vault eviction, and main-vault compaction and
  has a separately configurable soft physical admission boundary through
  `crawler.node_state_max_bytes` and `YAGO_CRAWLER_NODE_STATE_MAX_BYTES`, which
  default to 10% of the effective storage quota capped by free space after the
  node reserve. An unlimited quota uses 10% of measured free space after
  reserve; an explicit size overrides the calculation, and zero disables it. Alert on the
  allocated-file gauge and filesystem free space; bbolt may keep free pages
  after live rows are deleted.
- **Eviction** — URLs and postings purged under quota pressure and sweeps that
  failed (`eviction_*_total`).
- **DHT** — inbound and outbound postings, batches and failures for the
  distributed index exchange. Inbound series observe only accepted YaCy wire
  endpoint traffic; local crawler ingest and local index writes do not affect
  them. RWI-to-URL reconciliation uses a process-local, non-durable 65,536-hash
  FIFO observation set. A newly stored identity increments once, an
  already-existing identity releases pending state without incrementing, and a
  rejected identity remains pending for retry. Eviction or restart can omit a
  correlation increment, but never changes accepted storage.
- **Peers** — connected-peer counts and probe outcomes.
- **Authentication** — admin authentication failures.
- **Queue depths** — the crawl and index backlog read live from the DHT gate
  snapshot at scrape time (`queue_crawl_depth`, `queue_index_depth`).
- **Search** — request count, latency, result count and partial failures,
  metered once at the search composition chokepoint so the YaCy, Tavily and
  portal surfaces share one view (`search_requests_total`,
  `search_latency_seconds`, `search_results`, `search_partial_failures_total`).
- **Crawl ingest** — batches absorbed, batches deferred back to the queue, and
  the extracted content bytes, URL rows and postings absorbed as the node ingests
  results from the crawl fleet (`crawl_ingest_batches_total`,
  `crawl_ingest_deferrals_total`, `crawl_ingest_content_bytes_total`,
  `crawl_ingest_urls_total`, `crawl_ingest_postings_total`).
- **Crawler run outcomes** — terminal-run totals for document candidates,
  accepted mutations, removals, pages with no document mutation, node rejections,
  pending ingest, and unclassified historical pages (`crawl_run_outcomes_total`).
  Fixed-cardinality rejection and no-mutation reason totals use
  `crawl_page_outcome_reasons_total{class,reason}`. The `/admin/crawl` monitor
  shows the current crawler-reported tallies; Prometheus counters advance when
  runs reach a terminal state.
- **Crawl search-index writes** — successful documents, failed write attempts,
  and one duration observation per Bleve batch or fallback write attempt
  (`crawl_search_index_documents_total`,
  `crawl_search_index_write_failures_total`,
  `crawl_search_index_write_duration_seconds`). A failed attempt contributes no
  successful document count, and these series carry no URL or error labels.
- **Crawl ingest stages** — fixed-bucket duration histograms for queue wait,
  delivery authorization and admission, observation history, lineage
  reservation, document canonicalization, content-cluster preparation, evidence
  preparation, lease acquisition, transition reads and recovery, candidate
  planning, projection-lease expansion, transition commit, output completion,
  cluster replacement, existing-cluster projection refresh and finalization,
  document-vault writes, search-index writes, outbound-anchor updates and
  document replacements, their index callbacks, fallback projections, target
  document visits, publication finalization, URL metadata writes, stale-posting
  sweeps, RWI posting writes, and recrawl recording
  (`crawl_ingest_stage_duration_seconds{stage}`). Stage labels use only this
  fixed vocabulary and never contain URLs or hosts. Compare each stage's
  five-minute p50 and p95 to see where ingest time accumulates, for example:
  `histogram_quantile(0.95, sum by (le, stage) (rate(crawl_ingest_stage_duration_seconds_bucket[5m])))`.
  Outbound-anchor document replacement includes its index callback; compare
  `outbound_anchor_document_replacement` with
  `outbound_anchor_index_callback` to separate the callback from the remaining
  replacement work.
  Transition commit measures grouped reconciliation after replay evidence has
  been durably stored; failed partial shard commits remain eligible for replay.
- **Vault update phases** — `vault_update_phase_duration_seconds{phase,attempt}` separates read-yield, writer-admission, global-gate, transaction callback, lazy shard-transaction opening, commit validation, per-shard commit, total commit, and total update durations. `attempt` distinguishes the initial pass, the concurrent fast path, the contended retry, and the full update. Shard-transaction and shard-commit observations are emitted once per touched shard and are nested within the transaction and commit totals; phase and attempt labels are fixed and contain no shard identifiers or crawl data.
- **Remote crawl** — opt-in YaCy delegation decisions by the fixed `action` and
  `outcome` vocabulary (`remote_crawl_decisions_total`). A decision with items
  advances by its bounded item count; a rejection or empty decision advances by
  one. Peer hashes, URLs, and errors are never metric labels.

The DHT Prometheus series are separate from the cumulative sent and received word
and URL values in the peer seed. Seed tallies include unflushed in-memory
observations. They coalesce the observations for 30 seconds. Each changed counter
then uses an independent single-record transaction. A later failure retains only
that counter and the not-yet-attempted counters. Committed values are not replayed.
While the periodic worker runs, a failed flush remains pending. The next cycle
retries the pending values. Graceful shutdown drains after HTTP and background
transfer producers stop. The drain uses a fresh five-second context. If the final
drain fails, the node logs one warning and does not retry. The pending values stay
in memory and are lost when the process exits. A process or host crash can lose
all pending observations since the last successful counter flush. Storage failures
can extend that period beyond one interval.

## Registration

Every collector registers on the shared registry at startup. A test constructs
all collectors on one registry and gathers it, so a duplicate metric name is
caught as a build-time regression rather than a startup panic in production.

## Admin history and System Monitor

The Admin console keeps a volatile ninety-point ring sampled every ten seconds.
It derives request, error, latency, DHT, queue, process CPU, process RSS, host
memory, and storage series from one registry gathering plus one `sysinfo` host
memory snapshot per interval. The initial gathering runs synchronously after the
queue collectors are registered. It immediately appends available queue, memory,
and storage gauges while seeding counter baselines, so the System Monitor and
Performance current-value cards need no warm-up interval. A sparkline and the
counter-derived request, error, latency, DHT, and process-CPU series require the
next successful sample, normally after about ten seconds. Console requests and
ten-second HTMX refreshes read the bounded ring and do not gather metrics or
inspect the host directly.

The Overview page has a separate process-local diagnostic refreshed with its
existing fifteen-second status fragment. On Linux, one `/proc/self/status`
snapshot supplies resident set (`VmRSS`), anonymous RSS (`RssAnon`),
file-backed RSS (`RssFile`), and shared-memory RSS (`RssShmem`); the Go runtime
supplies heap object bytes. Linux RSS is the sum of the three resident classes.
Go heap objects are an allocation measure rather than another RSS component, so
operators must not add that value to RSS. Each value remains independently
available or unavailable. This direct snapshot does not change the sampled
System Monitor history or add a Prometheus series.

The host-memory display pairs `sysinfo` total RAM with Linux
`/proc/meminfo` `MemAvailable`, the kernel estimate of memory available to new
applications without swapping. Its used value is `total - available`, so
reclaimable page cache is not presented as memory pressure. The parser reads at
most 1 MiB, accepts one decimal `MemAvailable` value in `kB`, rejects malformed,
duplicate, overflowing, or internally inconsistent values, and falls back to
the conservative `sysinfo` free-RAM value only when the field or file is absent.
Process RSS and host-memory meters use total host RAM as their maximum, while
their text retains the actual bounded values. Missing, stale, non-finite, or
invalid observations appear as `Unavailable`. This history is lost at restart;
a Prometheus server remains the durable history source.

When the node crawler runtime is enabled, the monitor also reads the broker's
concurrency-safe heartbeat snapshot. It reports busy fetch-worker jobs against
the effective maximum fetch concurrency per connected crawler. A worker slot
stays busy through page fetch, parsing, and result publication, so the numerator
and configured denominator describe the same bounded pipeline resource. An
enabled runtime with no connected crawler hides the row because no worker
capacity exists to measure; a mixed or older connected fleet that has not
reported the optional measurement reports `Unavailable`. A report expires after
three normal heartbeat intervals, so a connected stream with missed heartbeats
cannot preserve stale utilization. Multiple crawlers use their aggregate
capacity and retain the crawler count and per-crawler limit in text. Disabling
the crawler runtime also removes this row. This live value is not retained in
the ten-second history and does not trigger a metrics gathering or host scan.

The Performance page's Crawler pulse refreshes its server-rendered fragment
every five seconds and combines current activity with the run registry's
five-second cumulative progress reports. It calculates fetched
and indexed pages per minute independently from tally deltas across up to the
last 60 seconds; the configured per-run page rate is not used as measured
throughput. Process totals include deltas from completed runs, so short orders
remain visible after their run ends. A rate needs two reports and expires when
its last sample leaves the 60-second window. Rates are grouped by the current
crawler process session, and the table shows a short process ID beside the
persistent worker identity. Rates are volatile and are lost on node restart.
The per-process table keeps missing or stale activity unavailable rather than
treating it as idle. Its signals are deterministic: queued orders with no
workers, dominant fetch-admission waits, occupied capacity, or mostly idle
fetch slots. The page does not change worker limits or crawl policy.

The heartbeat's optional `fetch_admission_waiting` value counts active jobs
parked on a fetch-start or per-process rate governor. It is reported separately
from the active count, so a high wait share indicates a rate ceiling rather than
useful additional concurrency. This field is additive on the node-crawler gRPC
contract and does not add a Prometheus series or YaCy wire field.

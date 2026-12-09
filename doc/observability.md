# Observability methodology (OPS-07)

The node's metrics follow two complementary methods on one Prometheus
registry, served at `/metrics` on the ops listener (behind the admin guard;
scrape with a session or a reverse-proxy exemption).

## RED — every request-serving surface

Rate, Errors, and Duration for each HTTP endpoint:

| Signal | Metric |
|---|---|
| Rate + Errors | `http_requests_total{endpoint,code}` — errors are the 4xx/5xx series |
| Duration | `http_request_duration_seconds{endpoint}` histogram |

Search adds its own quality series (`search_*` from SearchMetrics), and the
crawler exposes `yacy_crawler_*` on its own optional listener.

## USE — every bounded resource

Utilization, Saturation, and Errors for the node's capacity-bounded parts:

| Resource | Utilization | Saturation | Errors |
|---|---|---|---|
| Document/RWI storage | `storage_*` used-bytes vs quota | eviction activity (`eviction_*`) | write failures surface as request errors |
| Crawl pipeline | `queue_crawl_depth`, `queue_index_depth` gauges | ingest deferrals (`crawl_*` deferred counters) | `crawl_*` rejected counters |
| DHT intake | slot-bounded (fixed) | `intake_rejections_total{gate="dht_transfer"}` | protocol-level busy answers |
| Inbound remote search | slot-bounded (fixed) | `intake_rejections_total{gate="remote_search"}` | — |
| Web fallback engines | — | per-engine backoff (debug log) | provider errors degrade to empty answers |
| Crawl fetch governors | `yacy_crawler_jobs_active` | `yacy_crawler_fetch_admission_waiting`, `yacy_crawler_fetch_admission_seconds` | fetch failures (`yacy_crawler_fetch_failures_total`) |

### Reading the crawl fetch governors

Two governors bound crawl throughput: the fleet fetch-start permit and the
per-process page-rate budget. A job waiting on either is still counted in
`yacy_crawler_jobs_active`, so that gauge alone cannot distinguish a busy crawl
from a throttled one. `yacy_crawler_fetch_admission_waiting` is the subset of
those active jobs parked on a governor: when it approaches `jobs_active`, the
crawl is rate-limited rather than working, and raising fetch workers will not
help until the page-rate ceiling is raised.
`yacy_crawler_fetch_admission_seconds` gives the wait distribution.

Admin Performance shows fetched and indexed pages per minute from recent
progress-report tally deltas across the last 60 seconds, including runs that
finished during that window. Rates are grouped by crawler process session; the
configured per-run rate remains a separate value on the Crawler page. Activity
and admission waits come from recent heartbeats, while a measured rate expires
when its last progress sample leaves the window. The pulse does not infer an
idle worker from missing telemetry. Signals require both queue and current
worker evidence; they describe likely pressure and never change crawl settings
automatically.

A page the node's content-quality gate refuses is reported back to the crawler
and recorded as fetched, not indexed, so harvest rate below reflects refusals
honestly. `crawl_ingest_low_quality_total` counts them on the node.
`crawl_ingest_schedule_failures_total` counts stored pages whose durable crawl
profile or recrawl entry could not be written: they stay searchable but are not
scheduled for refresh until a later dispatch supplies one.

Conditional recrawl has its own outcome counters. On the node,
`crawl_recrawl_conditional_fetches_total` counts due recrawl orders sent with
the page's stored validators, `crawl_ingest_not_modified_recorded_total` counts
unchanged pages confirmed without a full download, and
`crawl_ingest_not_modified_refused_total` counts unchanged answers the node
could not accept. On the crawler, `yacy_crawler_not_modified_refetches_total`
counts the full fetches that follow a refused answer, so it tracks the node's
refused counter. Recorded divided by issued is the share of recrawls that saved
a full download; a rising refused rate means stored pages or their recrawl
schedules changed after their recrawl orders were sent.

`crawl_ingest_unchanged_recrawls_total` counts full downloads whose page equals
the stored document. The node acknowledges such a page without index writes.
This counter divided by `crawl_ingest_batches_total` is the share of ingest
that found no change.

## Saturation events

`intake_rejections_total` counts every request shed by a bounded intake gate.
A rising rate on a gate means that intake runs at capacity **before** latency
or error rates show it — alert on `rate(intake_rejections_total[5m]) > 0`
sustained for minutes, not on single spikes.

## Crawl health (OPS-09)

The crawl monitor derives bounded crawl-health signals from each run tally.
After 100 fetched pages, **harvest rate** is indexed/fetched and a running run
below 20 percent is identified as a possible spider trap or junk source. Link
redundancy is duplicates/(duplicates+fetched+failed+robots-denied); it remains
informational and high duplicate volume alone does not trigger a warning. After
100 aggregate fetched-plus-failed outcomes, **failure rate** is
failed/(fetched+failed); a running run above 50 percent identifies one or more
blocking or unavailable hosts. Every rendered share stays within 0–100 percent.
Indexing activity is read from Prometheus as
`rate(crawl_search_index_documents_total[1h])` against the queue depths. A full
age-of-index gauge would require a corpus scan and remains a follow-up.

## Internal tracing (OPS-10)

Every instrumented HTTP request roots a W3C Trace Context: a valid inbound `traceparent`
continues its trace with a fresh server span, otherwise a fresh trace starts
here, sampled 1-in-256. The trace
rides the request context; the peer fan-out stamps a child `traceparent` on
every outbound peer search. Public, peer and ops HTTP request logs use the
server-generated `serverSpanId` for local correlation. They do not copy the
incoming trace ID, span ID or client request ID into log fields. Sampled traces
retain their trace ID as an
**exemplar** on `http_request_duration_seconds` — Grafana links a slow bucket
straight to a live trace ID. Scope is deliberately this node plus its own
outbound legs; a full OpenTelemetry export would need a collector dependency
(ADR required) and is not planned until an operator asks for one.

## Search execution diagnostics

Tavily, portal, YaCy and Admin searches share the `search execution incomplete`
event. `failureCounts` identifies the affected stages and bounded cause
categories, without peer identifiers or error text. `retrievedRows` and
`totalResults` describe the search result. An execution error adds a bounded
`errorCategory`. A zero-row or error outcome is `WARN`; a usable partial result
is `DEBUG`. Without an execution error, complete searches and query-shape-only
notes do not produce this event.

Use `serverSpanId` to join this event with web-engine attempts and the HTTP
request record. The latter supplies the actual response status and duration;
a search diagnostic is not an HTTP status decision. HTTP request logs use the
registered route pattern or `unmatched` when no matched route was reached,
never the raw path or query string. Methods use standard HTTP names or `other`
for extension tokens.
Operational diagnostic records exclude query text, submitted URLs, credentials,
request bodies, peer identifiers and raw error messages. They remain available
when query logging is off and follow the ordinary log-level threshold.

## SLOs and burn-rate alerts (OPS-11)

`deploy/prometheus-rules.yml` ships recording rules and multiwindow
burn-rate alerts for the search availability/latency SLOs and a crawl-stall
hint; `doc/slo.md` explains the objectives and the page-vs-ticket split.

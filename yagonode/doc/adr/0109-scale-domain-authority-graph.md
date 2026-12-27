# 0109. Scale the domain authority graph

Date: 2026-12-27

## Status

Accepted

## Context

The authority calculation sampled at most 3,276 page votes for the full corpus.
The checkpoint also limited authority to 8,192 domains. A growing corpus lost
most independent domain edges before authority calculation. The corpus pass
already reads documents in bounded pages and does not block ingest between pages.

## Decision

Aggregate one vote per source page and target registrable domain during the
existing paced pass. Reject internal and ineligible links. Keep at most eight
votes per domain edge, with full-confidence votes before weak votes. Apply the
existing logarithmic edge weight and trust blend. Use compact domain identifiers
and array-based propagation. Do not calculate the graph in the query path.

Sort bounded runs in the vault. Read one 256-edge chunk per run during the
merge. Admit at most 32,000,000 page votes, 8,000,000 edges, and 2,000,000
domains. Admit at most 65,536 link occurrences per document after link-attribute
filtering and 16,384 target domains per page. Select links and page targets in
lexical order. Reject internal and invalid targets after document link selection.
Repeated URLs and rejected targets can displace other links. Admit votes and
domains in scan order. Keep edges in assigned identifier order. Log one warning
with dropped-item counts. Continue the other signal calculations.

Write graph names, edges, and authority in chunks. Switch one checkpoint pointer
after all new chunks are durable. A trust change writes a separate authority
generation and reuses graph chunks. Refuse an update based on an older checkpoint
generation. Remove temporary runs and obsolete chunks
after successful publication. Log cleanup failures and retry after a later
publication. Load the graph from the vault for trust changes. Keep the authority
table in memory for search. Store its sorted domain names in one string, with
32-bit end offsets and separate evidence values. Binary search finds each domain.
The table does not retain the graph or propagation arrays. An unknown domain is
different from a domain with zero evidence.

The scan is time-distributed, not a point-in-time snapshot. A write during the
pass makes the next scheduled pass scan again. Version 1 checkpoints remain
readable. Version 2 requires ordered, unique domain names and valid graph and
authority slots. A corrupt checkpoint triggers a rebuild. Version 0.0.101 refuses
version 2 and rebuilds the earlier sample.

## Alternatives considered

- Increase the global sample. This still loses edges as the corpus grows.
- Keep every page vote in memory. This makes working memory follow corpus size.
- Reject a pass when a document changes. Continuous ingest can prevent publication.
- Retain the graph in memory for trust changes. Trust changes are infrequent and
  the graph can be read from its checkpoint.

## Consequences

The new eight-page rule can differ from the earlier hash-selected pages when
confidence values differ. Bound selection depends on document scan order. The
warning counts occurrences at link and page-target limits, not distinct names.
A persistence failure leaves the new signals in memory and logs a warning.
The next due pass retries persistence even when the corpus has not changed.
A graph read failure during a trust change also causes the next due pass to scan.
A restart loads the previous durable checkpoint or rebuilds it.

A synthetic one-million-vote graph with two million domains retained 79.5 MB of
forced-GC heap for the published authority table. The prior sample retained
0.9 MB with the same table representation. The new graph retained all one
million independent edges. The earlier sample retained 3,276. Peak process RSS
was 515 MB for the new graph. These figures do not predict production memory or
ranking.

## Research

- [BigSparse: external-memory graph processing](https://arxiv.org/abs/1710.07736)
- [bbolt transaction and database behavior](https://github.com/etcd-io/bbolt/blob/main/README.md)

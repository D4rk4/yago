# 0107. Count peer copies once in federation

Date: 2026-12-27

## Status

Accepted

## Context

The peer result cache can store a metadata copy in the local document store.
A later search can find that copy and the same result from the live swarm.
The previous federation gave each list one vote, even when both held the same
peer evidence. It also kept the cached text instead of the live peer text.

## Decision

Store the origin of a downloaded page or a peer metadata copy. A peer copy
stores at most 64 stable supplier identities, each at most 256 bytes. A copy
without a stable identity has unknown origin. A live swarm row retains every
stable supplier identity. It is still one ranked list at federation.

A downloaded page and a live swarm row give one vote each. A peer copy gives
one additional vote when at least one stored supplier is absent from the live
row. When all stored suppliers are present, use the larger list contribution.
Use the same rule for an unknown origin. The source count is one in both cases.
Federation passes the local list first and the remote list second.

Use the downloaded page text and evidence ahead of peer text. Use the live
peer text and evidence ahead of a cached peer copy. With a first-seen bound,
use the stored peer copy because the index checked its first-seen time. Keep
local text for an unknown origin. Repeated ranking passes keep their score and
order. They count distinct identified peers across passes and count a repeated
peer once. For unequal peer weights, they scale support from the strongest pass.

An old record with a fetch time or a content type is a page. An old record
without both values has unknown origin. A new crawl delivery is a page even
without a fetch time. The old peer cache did not store a content type. Thus an
old index projection with a content type is a page without a document read.
The stored record and its projection give the same origin. Do not store the derived
page origin in that projection. An unchanged old page with a content type needs
no document or index write only to record its origin.

The peer cache does not replace an existing document. Hold its document-lineage
reservation from the presence check through the index write. Skip a URL that
exceeds the identity limit before the reservation and the write. A successful
page download replaces a peer copy and clears its suppliers. An empty render
does not replace the stored text. The crawl seed check continues to use the fetch time.

Tavily search keeps selected live text when the stored document is a peer copy.
Requested raw content still uses stored text. A stored page or unknown copy keeps
the stored title and text.

## Alternatives considered

- Give each supplier a separate federation vote. One cached list position can
  then outweigh an independent leading page merely because many peers supplied it.
- Treat every local and peer row as independent. This counts a cached copy and
  its live supplier twice.
- Rewrite old pages to add origin. The fetch time and index content type already
  provide the required evidence without a bulk rewrite.

## Consequences

Existing documents and indexes remain usable without a rebuild. A rollback to
v0.0.101 can read records with the added JSON fields. If that version rewrites a
record, it drops those fields. The next upgrade derives a page from its fetch
time and treats an unfetched copy as unknown. The filter upgrade in ADR 0108
writes each old index entry one time.

Safe search refuses a selected live peer row with an unknown safety rating.
The earlier warm cache admitted its local copy. The new result matches a cold
cache and is stricter.

A later web fusion gives new ranks, while the explanation shows federation votes.
The web fusion behavior is unchanged by this decision. The supplier bound can
omit suppliers from a stored copy. A comparison can then use one vote when an
omitted supplier is absent from the live row.

A synthetic copy with two supplier hashes used 866 bytes before and 941 bytes
after. Its index projection used 334 bytes before and 392 bytes after. These
measurements do not predict the size of every stored document.

## Research

- [Reciprocal Rank Fusion Outperforms Condorcet and Individual Rank Learning Methods](https://cormack.uwaterloo.ca/cormack/cormacksigir09-rrf.pdf)
- [Dependence-aware fusion research](https://arxiv.org/abs/2208.05574)

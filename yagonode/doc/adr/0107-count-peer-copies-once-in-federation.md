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
This rule does not depend on list order.

Use the downloaded page text and evidence ahead of peer text. Use the live
peer text and evidence ahead of a cached peer copy. Keep the local text for an
unknown origin. Repeated ranking passes keep their earlier score arithmetic and
order. They do not add source or peer-support evidence for a repeated pass.

An old record with a fetch time is a page. An old record without a fetch time
has unknown origin. The old peer cache did not store a content type. Thus an
old index projection with a content type is a page without a document read.
Do not store the derived page origin in that projection. An unchanged old page
needs no document or index write only to record its origin.

The peer cache does not replace an existing document. Hold its document-lineage
reservation from the presence check through the index write. A successful page
download replaces a peer copy and clears its suppliers. An empty render does
not replace the stored text. The crawl seed check continues to use the fetch time.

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
time and treats an unfetched copy as unknown.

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

# 0092. Reject a durable RWI staging log

Date: 2026-12-06

## Status

Accepted

[ADR-0103](0103-combine-the-transactions-of-one-ingested-page.md) changes one
fact of this record. A single-delivery tail now also splits its postings into
chunks of at most 8,192.

## Context

Crawl ingest groups deliveries and combines their RWI postings. Each nonempty
posting intake slice that reaches storage invokes one vault update. The vault
commits changed shards independently after the update callback. Grouped posting
intake can require more than one slice. A single-delivery tail sends its postings
directly to intake. The node acknowledges deliveries in the posting-intake tail
after their posting intake succeeds. Some deliveries, such as not-modified
observations, can receive acknowledgment before posting intake.

The coalescer accepts at most 64 deliveries per group. It also limits the
encoded group size and the wait for more deliveries. A crawler worker waits for
its ingest submission to complete before it takes another page. Completion can
be an acknowledgment or an error. Thus, available in-flight deliveries also
bound the group size. Raising the member cap alone cannot exceed that bound.

A durable staging log would write a second durable copy of staged postings
before their later bbolt merge. An append-file log would need checksum
validation and safe truncation of an incomplete tail during recovery. If a log
acknowledges postings before their merge, readers must see the staged postings.
DHT outbound selection, inbound transferRWI deduplication, and
`/yacy/search.html` would need a staged-read overlay or a wait for the merge.

## Decision

Do not add a durable RWI staging log for crawl ingest. Acknowledge deliveries in
the posting-intake tail only after all their required bbolt commits succeed.
With the default storage mode, these commits are durable. Shard commits and
posting chunks can fail after earlier writes succeed. Such a failure can leave
partial writes without acknowledgment of the affected tail deliveries. The node
can acknowledge other deliveries earlier.

Retain the existing posting journal storage and observation identity unchanged.
Do not connect the journal to ingest acknowledgment. Plan no further connection
work. Retain shard manifest version 3 unchanged. Rollback to a binary that
cannot read shard manifest version 3 requires a compatible stopped backup.

Deferred fsync remains an opt-in, default-off mode under
[ADR-0038](0038-bounded-loss-deferred-fsync.md). It permits a loss window and
is not an alternative that preserves the default durability guarantee.

### Alternatives considered

- **Larger coalesced groups.** More in-flight deliveries could increase group
  size without a staging log. The current member, size, and wait limits still
  apply. The built-in crawler truncates each submission to 8,192 postings.
  The node broker does not enforce that count for other senders. The node splits
  grouped intake into chunks of at most 8,192 postings. The singleton path sends
  its submitted postings directly to intake.
- **Key-sorted inserts.** Sorting postings by storage key could improve write
  locality. The benefit is not measured.
- **Per-shard or global write-ahead log.** Either log adds a durable posting copy
  and recovery work. Early acknowledgment also needs staged visibility or a
  wait for the merge.
- **bbolt options.** `NoFreelistSync` and `FreelistMapType` are already set.
  `NoSync` cannot meet the durable acknowledgment boundary. A different
  `PageSize` changes the database format and needs a migration for existing
  shards.
- **Pebble for RWI only.** This replaces the RWI storage engine and adds a
  third-party dependency. It needs a separate ADR, migration, and compatibility
  tests.
- **B-epsilon tree.** This replaces the storage engine. Its benefit for this
  workload is not measured.

## Consequences

Measure the per-shard posting distribution for each intake call before any
change to group size. Measure the effect of any proposed increase with the
existing member, size, wait, and posting chunk limits in view.

A later write-ahead log proposal needs a separate ADR with a measured benefit.
The current decision does not change the peer protocol or storage settings.

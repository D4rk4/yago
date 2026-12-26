# 0103. Combine the transactions of one ingested page

Date: 2026-12-26

## Status

Accepted

## Context

A crawler worker waits until the node stores its page durably. The node wrote
each part of a page in its own vault transaction. Every transaction commits each
changed shard separately, and each shard commit makes the storage device flush
its data.

Two pairs of these transactions change related records:

- The refresh schedule and the response validators of a page use one record.
- The removal of stale postings and the storage of new postings change the same
  word index.

The second pair also had a visible gap. After the removal and before the new
postings, a changed page had lost words. A failure in that gap kept the page
without its new words until the next delivery.

## Decision

The transaction of the refresh schedule also writes the response validators. The
node reads the accepted document before that transaction starts. If the read
fails, the node logs a warning and writes the schedule without validators. If the
transaction fails, the node tries to remove the earlier validators separately.

The transaction of the last posting chunk also removes the stale postings of
every page in the group. A failure or a capacity refusal rolls back both on each
shard that did not commit. The node returns the deliveries to the queue. A single
page now also splits its postings into chunks of at most 8,192. If the node
refuses a later chunk, the stale postings stay, because the page does not yet
have all its new postings.

Each shard still commits separately. The node acknowledges a page only after all
its durable writes. The storage format and the durability settings do not change.

## Alternatives considered

- Combine the content cluster phases. They record their intent before they act,
  so that recovery can continue them. A combined form needs a new recovery
  design.
- Use a staging log or larger groups. [ADR-0092](0092-reject-a-durable-rwi-staging-log.md)
  rejects them.
- Turn off the flush of each commit. This permits data loss after a power
  failure.

## Consequences

Shard commits for each group, measured on a development machine with 16 shards
and synthetic pages:

| Page state | 1 page | 4 pages | 16 pages |
|---|---|---|---|
| New | 51 to 50 | 97 to 93 | 202 to 186 |
| Changed | 50 to 33 | 96 to 76 | 152 to 120 |
| Unchanged | 5 to 4 | 16 to 12 | 43 to 27 |

The effect on a production node is not measured. The combined posting
transaction holds its shard locks longer than either former transaction. That
time is not measured.

The former removal ran without a capacity check. Now a node at its capacity or
under storage pressure keeps the stale postings until it accepts the new ones.

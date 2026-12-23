# 0097. Alternate vault write admission between writer classes

Date: 2026-12-23

## Status

Accepted

## Context

The vault admits two classes of writers. Concurrent writers can run together. A
contended writer runs alone and commits a group of up to 32 queued writes.

The admission gave priority to contended writers. A concurrent writer entered
only when no contended writer held or waited. A steady stream of contended
writers therefore blocked concurrent writers without a limit.

A probe ran two looping contended writers with holds of 30 ms. One concurrent
writer did not enter within 3 s in 5 of 5 runs. On a production node, one
waiting concurrent writer delayed other work for 7 s or more.

## Decision

The two classes alternate. When a contended writer leaves, all concurrent
writers that wait at that moment get one turn. The next contended writer enters
after the last writer of that turn leaves.

While a contended writer waits, a later concurrent writer waits for the next
turn. When no contended writer holds or waits, a concurrent writer enters at
once. A canceled waiter returns its place. The last waiting contended writer can
cancel while no contended writer holds. The waiting concurrent writers then
enter.

This is phase-fair admission for two writer classes. Brandenburg and Anderson
describe the rule for readers and writers. The Go `sync.RWMutex` releases
waiting readers in a similar way.

The bounds are:

- A concurrent writer waits for at most one contended hold. It can also wait for
  the current turn to end before that hold.
- While a contended writer waits, at most one turn runs between two contended
  holds.
- The two classes never hold the admission at the same time.

One contended hold can commit more than one group. The holder stops after the
group that contains its own write. Writes that join later do not extend the
hold. The group loop therefore needs no change.

The admission does not order waiting contended writers. The write queue still
commits writes in arrival order.

## Measurements

A temporary probe ran 8 looping contended writers with values of 512 bytes. Each
scenario ran for 4 s. The host had 8 cores and a load average from 5 to 12. The
table shows medians of 9 alternating runs on an XFS volume.

| Concurrent load | Contended writes/s before | Contended writes/s after | Concurrent writes/s before | Concurrent writes/s after |
| --- | --- | --- | --- | --- |
| None | 552 | 518 | 0 | 0 |
| 4 writers with a pause of 100 ms | 682 | 515 | 0 | 31 |
| 1 looping writer | 649 | 508 | 0 | 64 |
| 8 looping writers | 627 | 390 | 0 | 302 |

The contended class is slower while concurrent writers compete. Its median rate
is 22 % to 38 % lower. A comparison run by run gives a median loss of 12 % to
48 %. With 8 looping writers, the 99th percentile latency of this class rose
from 55 ms to 97 ms. The median concurrent write took 12 ms to 22 ms after the
change.

The figures have limits. Single runs differ by a factor of 2 to 4. The first row
does not use the new path, but its medians differ by 6 %. A memory file system
showed a similar loss of 16 % to 40 %. The figures do not predict production
rates.

### Alternatives considered

- **Keep contended priority.** Rejected. Concurrent writers have no wait bound.
- **Strict arrival order for both classes.** Rejected. A concurrent writer can
  wait for every contended writer before it. Mixed arrivals also prevent
  concurrent writers from running together.
- **A timer-based aging rule.** Rejected. The threshold has no natural value. A
  timer does not give a bound that counts contended holds.

## Consequences

Concurrent writers make progress during a steady contended load. Crawl ingest
and other contended work can be slower during that time. The change does not
make a contended hold shorter.

A turn has no size limit. All its writers start together. A writer that meets a
shard conflict moves to the contended queue, as before.

Settings, the stored format, the YaCy wire protocol, and deployment do not
change.

# 0096. Startup compaction for a mostly free crawl state

Date: 2026-12-23

## Status

Accepted

## Context

The node crawl state file `crawlbroker.db` uses default bbolt options. With default options,
bbolt writes the whole free-page list on every commit. A file of 1.93 GB with 99.7% free
pages and about 2 MB of live data produced a 3.75 MB write per commit. This accounted for
87.6% of the node's written bytes in a 299-second measurement.

The existing startup compaction runs only when the file reaches `crawler.node_state_max_bytes`
(default 4 GB). A file that never reaches that boundary never compacts. Free pages accumulate
as rows are deleted, and each commit pays the cost of writing the free-page list.

The free-share trigger must measure the free-page share without making startup fail when the
measure encounters a damaged file. bbolt v1.5.0 panics on a damaged free-list page or a torn
live page during the read-only open with `PreLoadFreelist: true`.

## Decision

At startup, the node compacts `crawlbroker.db` when the file is at least 64 MiB and at least
half of its pages are free. The measure opens the file read-only with the existing lock
timeout, reads bbolt statistics, and closes. The thresholds are named constants in the
implementation file.

When the file is at or above the configured maximum, the size trigger fires and the measure
does not run. This prevents a panic on a damaged free-list page from blocking the compaction
that would repair the file.

When the measure fails for any reason, the node logs a warning and applies only the size
trigger. The measure failure does not make startup fail.

The completed compaction log records whether the free-page share was measured. When the share
was measured, the log records the share value.

### Known limits

A torn live page in a file above 64 MiB and below the maximum causes the measure to panic.
The file is left unchanged, and the authoritative open either panics on the same torn page or
succeeds if the page is not yet live in the B-tree. bbolt v1.5.0 offers no unmapped free-count
read that would avoid the panic. A `recover()` cannot make the measure safe because a memory
fault is fatal without `debug.SetPanicOnFault(true)`, and a panic thrown inside `bolt.Open`
unwinds past the caller with the mmap and the shared flock still held.

The compaction headroom check reserves the whole source file size, not the live data size. On a
file of 1.93 GB, the compaction needs 1.93 GB of temporary free space even though the copy
uses 2 to 17 MB. When free space is short, compaction is skipped with a warning.

### Alternatives considered

- **Measure the free-page count without mapping the file.** Rejected. bbolt v1.5.0 does not
  offer such a path. A read-only open with `PreLoadFreelist` maps the file and asserts page
  identity on read. A read-only open without `PreLoadFreelist` does not populate
  `Stats().FreePageN`.

- **Add a `recover()` to the measure.** Rejected. A memory fault is fatal without
  `debug.SetPanicOnFault(true)`. A panic thrown inside `bolt.Open` unwinds past the caller
  with the mmap and the shared flock still held.

- **Compact periodically instead of at startup.** Rejected. The task requires the existing
  startup compaction path. The free pages can collect again while the node runs.

- **Lower the boundary default to 1 GB or less.** Rejected. The operator can set the boundary
  through the admin console. A low boundary also rejects fresh order enqueue.

### Consequences

The first start after the upgrade can compact a large mostly free file once. The compaction
needs temporary free space. No operator action is necessary.

The measure runs only when the file is at or above 64 MiB and below the maximum. A small file
is not opened. The measure is a shared flock, so a second node holding the file makes the
measure wait up to the 5-second timeout and then warn.

The trigger runs only at startup. Free pages collect again while the node runs. The per-commit
free-page list write is not stopped by this change.

The completed compaction log records whether the free-page share was measured and, when
measured, the share value. The size trigger does not measure.

## Verification

- The focused tests exercise both the size trigger and the free-share trigger.
- The measure failure test asserts that the size trigger still decides and startup continues.
- The boltvault tests exercise the measure on a file with deleted rows and a compact file.
- The mutator killed 16 of 16 sites in the new code (with control run verifying 16 survivors
  when an unrelated test is selected).
- The mutator killed 8 of 8 sites in the boltvault free-page measure (with control run
  verifying 5 survivors when an unrelated test is selected).
- The startup compaction file has 26 pre-existing mutation sites that the focused tests do not
  exercise. Those sites are outside the scope of this change.

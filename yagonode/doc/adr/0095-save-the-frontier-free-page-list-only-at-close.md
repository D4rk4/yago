# 0095. Save the frontier free-page list only at close

Date: 2026-12-23

## Status

Accepted

## Context

The crawler stores its frontier in one bbolt file. By default, bbolt writes the
complete free-page list in every commit. In production, the file is about 2 GB,
and about one third of its pages are free. Each commit writes about 1.3 MB for
the list. These writes are most of the bytes that the crawler writes.

bbolt can keep the list in memory only. Then the file has no saved list. At the
next open for writing, bbolt reads every reachable page to make the list again.

## Decision

Open the frontier database with `NoFreelistSync` and the map free-list type. Use
these options for every open of the database, which includes startup compaction.

Before each close, save the free-page list with one empty commit. Change the
option inside that commit, so that no other commit reads it at the same time. If
this commit fails, log a warning, close the file, and return all errors.

When an open takes more than 10 seconds, log one warning with the elapsed time.

Do not add a setting or an environment variable.

### Measurements

The measurements use a synthetic file with the shape of the production file. The
file has 505,533 pages, 32% free pages, and 3.6 million keys.

| Commit | Default options | New options |
|---|---|---|
| Bytes written, mean | 1,327,104 | 28,672 |
| Latency, p50 and p95 | 5.3 ms and 11.8 ms | 5.0 ms and 11.4 ms |

| Open of a file that is not in the page cache | Time | Bytes read |
|---|---|---|
| Default options, saved list | 169 to 205 ms | 1.31 MB |
| New options, after a save at close | 174 to 292 ms | 1.31 MB |
| New options, after a killed process, 5 runs | 150 to 227 s | 1,407 MB |
| Default options, no saved list, 1 run | 284 s | 1,407 MB |

The save at close takes 7 to 10 ms and writes 1.30 MB.

These figures have limits. The test disk is not the production disk. The host had
a load average of 11 to 14. Each commit wrote one small value. The test did not
include concurrent access, long operation, or a real power loss. The figures do
not predict production times.

### Alternatives considered

- **Keep the default options.** Rejected. Every commit writes the complete list.
- **Use `NoFreelistSync` without the save at close.** Rejected. Every start reads
  the complete database, also after a clean stop.
- **Compact the file at intervals.** Rejected. The frontier continues to delete
  and add records, so free pages increase again.

## Consequences

- A commit writes much less data.
- The number of sync calls for each commit does not decrease. bbolt makes two.
- Commit latency did not improve in the measurement.
- After a kill, a panic, or a power loss, the next start reads the complete
  database one time. This start can take minutes.
- A file with damaged key order and no saved list causes a panic at open. The
  same damage in a file with a saved list does not stop the open. A service
  manager that restarts the crawler can then repeat the panic.
- After a failed commit, bbolt reads the complete database inside the running
  process.
- An earlier release can open the file. After an unclean stop, the earlier
  release reads the complete database one time.
- A service manager can kill the crawler before the save at close completes. Then
  the next start reads the complete database.
- The YaCy wire protocol, the settings, and the deployment files do not change.

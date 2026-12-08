# 0093. Persist RWI shard filters across clean restarts

Date: 2026-12-08

## Status

Accepted

## Context

RWI shard filters reduce unnecessary vault reads. ADR-0063 moves filter rebuilds
into background work. A clean restart repeated the scan even when no shard data
changed. A stale filter can hide a stored posting. A side set records terms added
after the static filter was built.

## Decision

On clean shutdown, checkpoint every shard before saving any filter. A failed
checkpoint prevents that shard's filter save. Continue to close every shard.
Report checkpoint, fallback sync, and close failures together. A filter save
failure logs a warning and does not change the shutdown result.

For each eligible shard, commit a fresh 16-byte random generation in the reserved
`__word_filter_generation__` bucket. Exclude degraded filters and shards with
uncertain publication. After the commit, save the filter and uncovered side terms
in a mode 0600 sidecar. Unlink an existing sidecar before exclusive creation.
Do not follow a symbolic link. A save failure removes the sidecar when possible.

Before serving, open each sidecar without following symbolic links. Reject
non-regular files. Read and check the header before reading the body. Check the
format, version, shard identity, generation, geometry, side set size, and exact
file size. A missing or mismatched generation prevents restore. A valid filter
requires a side set no larger than the fingerprint array in bytes. A larger side
set causes a background rebuild. Check the checksum while reading the body.

Read the current shard identity before any consumption commit. If the generation
bucket exists, delete it in a durable transaction before using a filter. This
transaction forces synchronization even when deferred fsync is enabled. A failed
delete stops startup with a consumption error. Remove the sidecar after the
delete. A removal failure logs a warning and does not stop startup. The node does
not sync the sidecar directory for consumption. A missing, damaged, incompatible,
or stale sidecar installs a conservative filter and schedules a rebuild.

The identity uses the canonical published shard path. bbolt retains a temporary
path after a compaction or split rename. The supported operating procedure permits
one node process per data directory. A golden test binds fuse query semantics to
the file version. Restore totals and filter build progress use INFO records.

### Alternatives considered

- **Directory sync for consumption.** Rejected. A generation deletion prevents
  reuse even when a sidecar remains or reappears after a power loss.
- **Rename and sync sidecar publication.** Rejected. A missing or damaged sidecar
  causes a rebuild. The accelerator does not require independent publication.
- **Periodic rebuild only.** Rejected. It cannot prove a saved filter is current.
- **Runtime library identity.** Rejected. A golden test checks pinned fuse
  fields and query behavior. A semantics change requires a new file version.

## Consequences

A clean restart can restore completed filters without an RWI scan. A crash,
checkpoint failure, damaged file, changed shard, or unfinished rebuild uses a
conservative filter until background maintenance completes. A generation delete
failure requires storage repair before startup can continue.

Older binaries ignore sidecars and do not consume the reserved generation. A
split can copy or delete the generation key. A copied key cannot match a sidecar
for a different shard inode. A deleted key causes a rebuild. A split changes the
source transaction ID. In-place restore, rollback, and a later upgrade are safe.
A missing or changed generation causes a rebuild. The `restore.sh` procedure
creates new inodes, so every shard rebuilds once after a restore. An operator can
delete sidecars while the node is stopped to request a rebuild. Sidecars do not
replace vault backups. The YaCy wire protocol and deployment settings do not
change.

## Correction (2026-12-08)

The node checks the side set size limit before the shutdown checkpoint. A filter
that exceeds the limit is not stamped or saved, and the node logs a warning. The
generation commit is now the shutdown checkpoint transaction. Each eligible shard
gets one transaction, not an empty checkpoint and a second generation commit. A
failed generation commit logs a warning, and the node then writes the empty
checkpoint without a filter save.

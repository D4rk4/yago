# Shard startup and quarantine

The node opens each vault shard before it serves requests.
A failed open stops startup unless bbolt returns the exact `ErrChecksum` error.
Lock timeout, permission, capacity, mapping, unsupported-version, invalid-database, and unknown errors do not authorize quarantine.
Wrapped and combined errors also stop startup.
The node attempts to close each shard that it opened before the failure.
This startup cleanup does not report close failures.

## Checksum quarantine

An exact checksum error permits the node to preserve the failed shard with a `.quarantine` suffix.
The node creates an empty replacement only after archive preservation succeeds.
The other shards remain available after successful startup.
Data from the failed shard remains in the archive, not in the serving vault.

An existing archive stops this replacement operation.
The node does not overwrite archive files, directories, or symbolic links.
A failed archive operation stops startup without an attempt to open a replacement.
A failed replacement open leaves the archive available for inspection.

The archive move uses Linux `renameat2` with `RENAME_NOREPLACE`.
The filesystem must support that operation.
Unsupported operations stop startup without a fallback that can replace an archive.
This path supports the published Linux amd64 and arm64 targets.
Non-Linux source builds are not supported by this path.

## Error limits

The classification uses the diagnostics from pinned bbolt v1.5.0.
Its invalid-database error can conceal a read failure.
A wrapped checksum error can include an unmap failure.
Neither error permits automatic replacement.

An exact checksum error is not a complete file-integrity or format check.
bbolt can return it when one metadata page has checksum damage and another has an unsupported version.
That combined metadata condition remains eligible for quarantine.
The node preserves the original bytes instead of attempting format repair.
bbolt can also discard cleanup errors after a failed open.
The node cannot classify errors that bbolt does not return.

## Mapping reserve

Each shard reserves virtual address space when it opens.
The reserve is twice the shard file size, rounded up to 1 GiB, with a 4 GiB minimum.
The reserve does not exceed the largest 1 GiB multiple below the bbolt mapping limit.
bbolt v1.5.0 sets that limit to `0xFFFFFFFFFFFF` bytes on amd64 and arm64.
Its `internal/common/bolt_amd64.go` and `bolt_arm64.go` define the limit.
Its `db.go` rejects a larger mapping request.
After a successful write, the node requests an extension when the starting high-water size is within 2 GiB of the reserve.
The request can occur one write after the shard crosses that threshold.
The 2 GiB margin permits this delay unless one write exceeds the remaining margin.
A write that exceeds the reserve returns a typed error and requests an extension.
Each extension uses at most four times the file size, rounded up to 1 GiB, with an 8 GiB minimum.
Plan for a conservative bound of four times the data size plus 8 GiB for each shard.
For example, a 98 GiB vault with 14 shards can need up to 504 GiB of address space. A 39-bit arm64 kernel gives a process at most 512 GiB.
The reserve uses virtual address space and does not allocate the same amount of physical memory.
The process address-space limit and other mappings also reduce the space available for shards.
A memory reservation refusal returns a typed error with the shard and requested reserve.
Other open failures are reported as open failures and leave the shard unchanged.
The node logs an error when the shard reaches its extension limit.
The node extends one shard mapping at a time, and other extension requests wait.
Before it closes a shard for an extension, the node saves the shard free page list.
The reopen then does not scan the shard file to find free pages.
If that save fails, the node logs a warning and continues the extension.
Split and compaction also save the free page list of each new shard file.

Split and compaction wait for users of the affected shard.
When the node stops, the shard copy stops before its next record and the split cleanup stops before its next delete batch.
A stopped compaction removes its partial file and keeps the original shard in service.
Point reads, batch reads, and writes that touch only other shards can proceed during that work.
Batch reads use their context while they wait for a shard in read and write transactions.
Scans that require all shards can wait for the affected shard.
Root-record recovery excludes transactions across the vault when recovery work exists.
If the old shard handle fails to close after compaction publishes its replacement, the node logs a warning and continues.
The node syncs the replacement file and its parent directories before it publishes a new layout.
An uncertain publication blocks the affected shard until the node restarts.

## Word filter restart

Each shard has an RWI word filter that reduces unnecessary reads.
A clean stop writes one checkpoint transaction for each shard.
For an eligible filter, that transaction also stores a new filter generation.
After the node closes the shards, it saves each stamped filter beside its shard as a `.word-filter` file.
The file includes terms added after the last filter build.
The next start checks each file before it serves requests.
A valid file restores the filter without an RWI bucket scan.

The node binds each file to a random generation in its shard.
It deletes the generation in a durable transaction before it uses the filter.
A failed generation delete stops startup. Repair the storage fault before another start.
A sidecar removal failure logs a warning and does not stop startup.
A remaining sidecar cannot match a consumed generation.
The node rejects symbolic links and non-regular files.
It checks the header format, identity, generation, geometry, side set size, and exact file size before it reads the body.
It checks the checksum while it reads the body.

A missing, damaged, incompatible, or stale file causes a conservative filter and a background rebuild.
A side set larger in bytes than the fingerprint array also causes a rebuild.
The node checks this limit before the stop checkpoint.
A filter that exceeds the limit is not saved, and the node logs a warning.
A crash, failed checkpoint, uncertain shard publication, or unfinished rebuild causes a rebuild.
Root record recovery runs before the filter restore.
It changes a shard only when it restores a row or moves a conflicting row. That shard then rebuilds its filter.
The node moves each conflicting row once to a separate conflict area.
Later starts do not replay that row, so it does not cause another rebuild.
The conservative filter does not skip the shard, so it cannot hide a stored posting.
The node logs restore totals and duration at INFO level.
It also logs filter build start and completion at INFO level.
A build that leaves degraded shards logs a warning.

An older binary ignores the sidecars and does not consume the reserved generation.
A split can copy or delete a generation key. A copied key cannot match a sidecar
for a different shard inode. A deleted key causes a rebuild. A split changes the
source transaction ID. Rollback and in-place backup restore do not permit reuse
of a stale filter. The `restore.sh` procedure creates new shard inodes, so each
shard rebuilds once.
While the node is stopped, an operator can delete the sidecars to cause one rebuild.

## Operator procedure

Stop all processes that use the affected data directory before storage recovery.
Inspect the startup error before changing files.
Resolve lock ownership, permissions, capacity, or filesystem failures before another startup attempt.
Preserve every existing quarantine archive.
Restore damaged data from a compatible backup when required.
Do not treat an empty replacement shard as recovered data.

## Concurrency limits

This change does not add exclusive ownership of the data directory for the process lifetime.
It does not coordinate pathname replacement with another process or with inode-replacing compaction.
Deterministic tests cover error classification, original shard preservation, archive preservation, and replacement failures.
They do not reproduce a live two-process compaction race or establish power-loss durability.
The supported operating procedure remains one node process per data directory.

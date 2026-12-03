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

The classification uses the diagnostics from pinned bbolt v1.4.3.
Its invalid-database error can conceal a read failure.
A wrapped checksum error can include an unmap failure.
Neither error permits automatic replacement.

An exact checksum error is not a complete file-integrity or format check.
bbolt can return it when one metadata page has checksum damage and another has an unsupported version.
That combined metadata condition remains eligible for quarantine.
The node preserves the original bytes instead of attempting format repair.
bbolt can also discard cleanup errors after a failed open.
The node cannot classify errors that bbolt does not return.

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

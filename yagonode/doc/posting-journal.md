# Posting journal status and storage upgrade

The posting journal is not connected to crawl acknowledgment.
Crawl ingest still waits for synchronous RWI posting writes.
No further work to connect the journal to acknowledgment is planned.
No production throughput improvement is established for this journal.

## Observation identity

Each successful crawler claim for a new fetch receives a new observation ID and UTC time.
A recovered page receives new values when the crawler claims it for another fetch.
Transport retries of one encoded batch retain the same identity and payload.
The node orders completed observations by time, then original ID, for each source URL.
An equal identity requires matching retained payload evidence.
The node refuses a conflicting payload or an equal legacy identity without evidence.
A newer successful observation can replace that legacy record.
A legacy retry cannot supply the evidence missing from its stored record.

## Storage format

Storage startup upgrades shard manifest versions 1 and 2 to version 3.
The upgrade preserves shard routing and stored records.
New storage also uses version 3.
An existing version 3 manifest is validated and synchronized without changing its routing.
Binaries that cannot read manifest version 3 refuse this format.
An empty posting journal does not permit a downgrade.

Startup requires readable storage directories and ancestors through the visible filesystem root.
The filesystem must support synchronization of these directories.
The filesystem and hardware must honor file synchronization.
Operator-provided mount sources and symbolic-link paths must already be durable.
Startup refuses an unreadable manifest or a required synchronization failure.
Manifest and startup-lock symbolic links must use relative paths that remain inside the vault directory.
Startup refuses absolute links and links that leave this directory.
The selected vault directory can itself use an operator-provided symbolic-link path.

## Upgrade and rollback

1. Stop older services before the upgrade.
2. Prevent older services from starting during the upgrade.
3. Install matching node and crawler binaries from one published release.
4. Start and verify the node before starting the crawlers.

Use the supported backup procedure for the deployment target.
Preserve existing backups.
For rollback to a binary that cannot read manifest version 3, restore a compatible stopped backup before you start it.
Do not edit the manifest version to bypass the format check.

## Failure limits

The vault does not provide atomic commitment across shards.
A failed update can leave some shards committed.
The journal retains intent and conservative accounting after an uncertain attempted mutation.
Its storage fault refuses further journal appends and replay progress.
Ingest acknowledgment does not consult this fault.
This policy does not cover every independent storage writer.
It cannot retract an acknowledgment already sent.

Ordinary process interruption and a storage I/O failure are different cases.
An I/O failure requires operator storage recovery.
Reopening storage or repeating synchronization does not prove that the failed write became durable.
The existing deferred-fsync setting retains its power-loss limits.
The startup format guard does not establish lifetime engine ownership or general split crash consistency.

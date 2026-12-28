# 0108. Index filter candidates without a blocking upgrade

Date: 2026-12-27

## Status

Accepted

## Context

Common filtered searches examined every lexical match before they returned rows.
The 100,000-hit and five-second limits could stop a frequent search before its rows were available.
Phrase and literal checks also use stored documents to confirm text conditions.
The released index does not contain the new filter fields.

## Decision

Add versioned filter postings for site, domain, language, file type, dates, and content class.
Use these postings to select candidates before stored-document checks.
Keep the existing exact checks as the authority for each result.
Keep domain label boundaries, date boundaries, and unknown-value behavior unchanged.
Use the same candidate rules for memory and disk indexes.

Check each shard for the current filter version in the reader that runs the query.
Include unversioned documents as residual candidates on an incomplete shard.
Search remains available while a background upgrade adds the new postings in place.
The upgrade reads stored documents before it locks index mutations.
It checks each selected index entry again before it writes or removes that entry.
It retains unreadable or unpreparable documents as unversioned candidates and logs their count.
It processes one shard per batch, with at most 128 documents and 4 MiB of extracted text.
One larger document can occupy a batch alone.
After each nonempty batch, the upgrade pauses for at least 100 milliseconds or the batch duration, whichever is longer.
The batch duration excludes the storage admission wait.
A restart continues with entries that still lack the current version.
Each upgrade batch that writes invalidates cached search entries.

Keep the first result page in score order.
When that page contains every raw match, use it for the rows, total, and facets.
Otherwise, fill the row window in score order and skip repeated document IDs.
When an exact count is required, scan candidates separately in document-ID order without scores.
A completed count returns exact facet counts for each retained dimension.
A dimension with more than 16,384 distinct labels is omitted.
A count that stops at the hit or time budget returns a lower-bound total without facets.
A full later page at the hit limit returns a lower bound even when the reported total equals the limit.
A successful short later page completes the row or count scan.
A failed shard returns an error on every page.
An unfilled row window that uses multiple pages is partial if a write overlaps its scan.
The scan checks that the index write version is even and unchanged across the row pages.
A complete first page and a full row window do not need this check.
A separate completed count retains its total and facets when the row window is partial.
Without a separate count, a partial row window has a lower-bound total.
A completed row window remains available when the count budget ends.
A text-condition request without facets keeps its confirmed-lookahead behavior.
Each page uses a new reader, not a point-in-time snapshot.
Concurrent changes can move a result across the score cursor.

## Alternatives considered

- Rebuild every shard before serving search. This blocks search and adds a large write burst.
- Keep every count in score order. Concurrent writes can move an ID across the page cursor.
- Hold one reader for the complete count. This retains a long-lived index snapshot.
- Trust the later global total at the hit limit. Concurrent writes can keep that total unchanged while IDs remain.

## Consequences

Existing shards remain searchable during the paced upgrade.
Selective filters can reduce stored-document reads before the scan budget ends.
An incomplete shard can still require a broad residual scan.
A full count can still reach its time or hit budget.
The row and count scans can observe index changes between pages.
Neither scan is a single-time snapshot.

A local rollback test used the v0.0.101 source at `d09afabe`.
It opened an upgraded index, searched it, and wrote entries without filter postings.
The current version then searched and upgraded those entries.
The test used four synthetic documents and a synthetic document directory.

On 100,008 synthetic old-schema documents with empty extracted text, the upgrade took 188.306 seconds.
It wrote 828,510,208 bytes in that single run.
Actual time and write volume depend on document sizes, storage, and concurrent work.

## Research

- [Bleve query documentation](https://blevesearch.com/docs/Query/)
- [Using Additional Indexes for Fast Full-Text Search of Phrases That Contain Frequently Used Words](https://arxiv.org/abs/1801.09079)

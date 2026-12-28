# 0108. Index filter candidates without a blocking upgrade

Date: 2026-12-27

## Status

Accepted

Amends [ADR-0076](0076-keep-local-search-observation-only.md) for the background filter upgrade.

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
Compare an international host name in its ASCII form, so that its Unicode and ASCII spellings are one name.
Use the same candidate rules for memory and disk indexes.

Check each shard for the current filter version in the reader that runs the query.
Include unversioned documents as residual candidates on an incomplete shard.
Search remains available while a background upgrade adds the new postings in place.
The upgrade reads stored documents before it locks index mutations.
It checks each selected index entry again before it writes or removes that entry.
It removes an entry only after the document store proves that the document is absent.
Search already hides such an entry, so no visible page disappears.
Search requests continue to make no index changes.
It retains corrupt or unpreparable documents as unversioned candidates and logs their count.
A storage read failure stops the upgrade with a warning, and the next start continues it.
It processes one shard per batch, with at most 128 documents and 4 MiB of extracted text.
One larger document can occupy a batch alone.
After each nonempty batch, the upgrade pauses for at least 100 milliseconds or the batch duration, whichever is longer.
The batch duration excludes the storage admission wait.
A restart continues with entries that still lack the current version.
Each upgrade batch that writes invalidates cached search entries.

Request the first 256 raw matches in score order, with document ID as the tie breaker.
When that request contains every raw match and the examination completes, use it for the rows, total, and facets.
When its row window is full and no exact total or facets are necessary, return a lower bound.
Otherwise, make one larger request with the same order.
Permit at most two larger requests for each index through the end of their examinations.
Wait for admission within the existing scan budget.
If the budget ends during the wait, retain the first row list as a lower bound.
If the caller cancels, return the cancellation error.
Do not request the stored candidate field when the request cannot use it.
Retain the analyzer field.
If the first total is at most 100,000, request 100,000 hits.
If the first total is larger, request 16,384 hits.
Examine the second hit list from its beginning with new rows, totals, facets, and orphan records.
Do not combine the two lists or reuse documents from the first examination.
This can add up to 256 document reads.
A complete examination of all hits in one request gives an exact total and facets.
A facet dimension with more than 16,384 distinct labels is omitted.
A hit limit, window limit, or time budget can stop the examination early.
Then return a lower-bound total without facets.
Set `Partial` only when the returned row window is not full.
If the second examination stops early, retain the longer row list and select the second on a tie.
If the second request times out before it returns hits, retain the first row list.
A failed shard or a short hit list returns an error on either request.
Each request reads one snapshot per shard.
The shard snapshots and the document store do not form one global atomic snapshot.

## Alternatives considered

- Rebuild every shard before serving search. This blocks search and adds a large write burst.
- Combine score-ordered pages and a separate document-ID count. Concurrent writes can move IDs across page cursors.
- Mark every overlapping multi-page scan partial. Frequent writes can turn valid local answers into search failures.
- Trust a later global total at the hit limit. Balanced writes can keep that total unchanged while IDs remain.

## Consequences

Existing shards remain searchable during the paced upgrade.
The index document count can decrease during the upgrade, because entries without a stored document leave the index.
Estimated result totals can decrease for the same reason.
The word statistics of the index also change, so the order of results can change.
A rollback does not restore these entries.
Selective filters can reduce stored-document reads before the scan budget ends.
An incomplete shard can still require a broad residual scan.
A broad request can still reach its time or hit budget.
For more than 100,000 raw matches, the second request examines at most 16,384 ranked hits.
A matching document below that window is not returned.
The larger request uses more transient memory than a 256-hit request.
In a synthetic 50,000-hit phrase search, one request had a sampled peak heap increase of 141 MB.
In a synthetic 50,004-hit facet search, one request had a sampled peak heap increase of 162 MB.
In a synthetic filtered search with 99,996 hits, one request had a sampled peak heap increase of 266 MB.
Five such requests at the same time had an increase of 531 MB.
These values are not memory limits and can differ with the corpus and workload.
Concurrent document-store changes can still affect the stored-document checks.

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

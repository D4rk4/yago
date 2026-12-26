# 0099. Send content words and cache the first swarm round

Date: 2026-12-26

## Status

Accepted

## Context

The swarm searcher sent all query words to each selected peer.
Function words made many peer searches return no rows.
The second round joined at most 8,192 index-abstract entries.
It could request URLs that the first round had already returned.
Repeated searches sent the same first-round requests again.

## Decision

The swarm searcher sends the content words of the query.
If no content word remains, it sends all query words.
Word hashes and negotiated evidence requirements use the same selected words.
Evidence ordinals refer to positions in the original query.

The second round runs only when a multiword first round returns fewer than
10 unique rows. It excludes URLs returned by the first round before it limits
the requested URLs. The join budget is 65,536 index-abstract entries per query.
One query retains its 32 peer-call limit. Each peer receives at most one
second-round request.

The node keeps a first-round cache in memory. An entry expires five minutes
after the first round ends. The cache holds at most 64 entries with a 16 MiB
accounting limit. The accounting includes row properties, match evidence, peer
seeds, and pending URLs.
It admits a round only if at least one peer returned a row and the round
completed without cancellation. It retains each peer's rows, peer failures,
and open second-round requests. It does not retain index-abstract word lists.

A cache hit skips the first round and sends only incomplete second-round
requests. A second-round request is complete when its peer returns a row.
An answer changes only the cached round that asked for it.
A hit does not change peer reputation. The denylist, safe search, evidence
filter, and ranking run after the cache on every request. Admin search
explanation does not use this cache. The fan-out log records a
`firstRoundCached` field. The cache has no operator setting.

## Alternatives considered

- Send all words. This can prevent peers from returning useful rows.
- Cache empty answers. A blocked peer can return an empty answer.
- Cache word lists. Retain only the rows and pending requests needed for reuse.
- Add a third round. It can exceed the stock peer repeated-request limit.

## Consequences

Peers can return more candidate rows, but those rows still need evidence.
The language-neutral content-word rule can remove a word from another language.
The evidence filter still applies to every candidate. A repeated search can use
cached peer rows for up to five minutes. Concurrent identical searches can still
send separate first-round requests. The cache does not change the wire format.

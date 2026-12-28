# Yago node

The node provides local search, YaCy peer exchange, a public portal, and a
Tavily-compatible API. Local search uses a document store and a full-text index.
The YaCy reverse word index is the peer exchange layer. External web search is
optional and is disabled by default.

A cached peer copy and a live peer result have one federation vote when all
stored suppliers returned the result. A copy with another supplier has an
independent vote. A downloaded page and a live peer result have independent
votes. The node uses live text for a peer copy and page text for a downloaded
page. A first-seen bound selects the stored peer copy. A copy with unknown
origin keeps the local text. Tavily raw content uses stored text when requested.
Stored text is used only when it satisfies the phrases, joined words, and short
words of the query.
Safe search refuses a live peer result with an unknown safety rating. The same
rule applies to a stored copy of a peer result.

Local search inspects up to 30 candidate documents for ranking evidence in the
normal path. A relaxed search can inspect up to 50. The request deadline can
stop this work sooner. A local document candidate without stored text evidence
keeps its coverage and proximity signals unknown. Its lexical fallback key does
not fall below its own normalized retrieval key. It is not a bound on
full-document proximity. The extra document reads can increase search latency.

Existing ranking snapshots and indexes remain readable without a rebuild.
Serving now treats missing values as unknown for legacy models as well. A model
trained with earlier zero-filled evidence can change its order. Retrain and
evaluate it before promotion. See `doc/yagorank.md` for the ranking limits.
Use `doc/search-benchmark.md` to compare public search results with judged data.

## Search conditions

Put a phrase in straight single or double quotes to require its words in order
in one field. Typographic quotes separate ordinary words. A positive
single-quoted group with one word remains ordinary. Use a minus before a quoted
phrase to exclude that phrase. Punctuation between adjacent words is allowed.
A negative joined word excludes its adjacent words, not each word separately.
Dotted numbers and symbol literals use exact matching. A sole one-character
word remains searchable. Some lowercase one-character words inside longer
queries remain optional and do not change ranking.

A positive `site:` selects the exact host and its `www.` form. A negative
`-site:` excludes the host family, including subdomains. Bare and `www.` forms
are equivalent for exclusions. Negative `inurl:`, `tld:`, `filetype:`,
`language:`, and `author:` modifiers exclude matching values. Unknown language
does not match a language exclusion. `-near` excludes the word `near`, and
`-/date` is ignored. An unclosed positive quote is not a phrase. An unclosed
negative quote excludes the remaining ordinary words.

Peer and web titles and snippets can confirm required conditions. Eligible peer
page checks can also confirm them from page text. A duplicate peer row can supply
an author when the retained row has none. A kept row does not prove that a
negative condition is absent from an unchecked body. A confirmed page can
produce a snippet from a different passage.

A lower-bound total states the minimum number of confirmed matching documents
before duplicate consolidation. A full row window with a lower-bound total is not
a search failure. A full page offers the next page within the 500-result window.
An empty conditional window that remains open does not prove that no matches
exist. A stop-word-only phrase can scan the whole index and reach the search
budget. Existing indexes do not need a blocking rebuild for these conditions.

The node adds filter postings to older disk indexes in the background. Search
remains available during this upgrade. A restart continues the upgrade. The node
keeps an unreadable document as an unversioned candidate and logs its count.
Filtered searches can use more reads until the upgrade completes. Each upgrade
batch that writes invalidates cached search entries.

The disk search scan has a 100,000-hit limit and a five-second maximum budget.
It first requests 256 ranked hits. When necessary, it makes one larger request.
For more than 100,000 raw matches, the larger request contains at most 16,384 hits.
A matching document below that window is not returned. A limit can stop the scan
before it examines every hit. The response then gives a lower-bound total without
facet groups. It is partial only when the returned row window is not full.
A query with three or more distinct words can also find pages with some of the
words. Its total and facet groups count only the pages with proven words. If the
node cannot examine every such page, the total is a lower bound without facet
groups.
A denylist change applies to each search request that starts after the change.
An answer that is in preparation during the change can still contain a blocked
page. After a change, the node runs a search again for its next page. The rows can
thus move between pages. The node does not subtract a blocked page from the total
or the facet groups when the page is outside the examined rows.
A facet dimension with more than 16,384 distinct labels is omitted. Other
completed dimensions remain exact. Each request reads one snapshot per shard.
The shard snapshots and the document store do not form one global atomic snapshot.
An exact total describes the index snapshot. The node checks the current text of
at most the first 30 rows, or 50 rows when the query words are optional.

# 0105. Preserve user query conditions

Date: 2026-12-27

## Status

Accepted

## Context

The public query parser removed one-character words when longer words existed.
It also treated a negative site modifier as a positive constraint. A quoted
phrase supplied a ranking preference but did not require the phrase. A negative
phrase excluded each word instead of the complete phrase.

Existing Bleve indexes do not store term-vector positions for search fields.
The document store retains the text needed to check a phrase. Rebuilding the
index would require an independent mapping and migration decision. YaCy peers
use word hashes and do not index one-character words with longer query words.

## Decision

Keep user conditions separate from the peer word selection. Only straight single
and double quotes delimit phrases. Typographic quotes separate ordinary words.
Require a closed positive phrase in one field value. A positive single-quoted
group with one word remains ordinary. Exclude a closed negative phrase as a
whole. Match ordered adjacent words with Unicode normalization and case folding.
Allow punctuation between those words. Do not join text across field values. An
unclosed positive quote is not a phrase. An unclosed negative quote excludes the
remaining ordinary words. An excluded joined word without an exact literal
shape also excludes its words when they are adjacent.

Preserve significant one-character words, numbers, and joined token forms.
A sole one-character word remains searchable. An initial uppercase letter is
required when the existing multilingual stop-word set does not include it.
A required short word needs presence, not adjacency, so `model 4` can match
`model 5 with 4 GB`. A bare word does not match only its `#` or `+` form. Some lowercase
one-character words inside longer queries remain optional. They do not change
ranking. An experiment added those words to the optional expansion path. It did
not improve recall on 600 queries. It reduced English NDCG@10 for one query.
Do not use that variant.

Apply negative `site:`, `inurl:`, `tld:`, `filetype:`, `language:`, and
`author:` constraints to matching results. Unknown language remains eligible.
A negative site excludes the host family and treats bare and `www.` forms as
equivalent. Positive `site:` admits only the exact host and its `www.` form.
`-near` excludes the word `near`. `-/date` is ignored.

Use the existing index to retrieve candidates. Verify required and excluded
conditions against stored text before admission. Preserve the conditions in
relaxed and fuzzy retrieval. Keep expansion terms optional. Without facets,
stop after the requested rows and one confirmed lookahead row. Mark the total
as a lower bound. This stop is not a failure. If the caller has a deadline,
the scan budget is the smaller of five seconds and three quarters of the
remaining time. Without a caller deadline, the scan budget is five seconds.
A budget end returns confirmed rows with partial coverage and a lower-bound
total. A caller cancellation or document read failure remains an error. An
empty conditional window that remains open does not prove that no matches
exist. The memory index materializes these requests and gives an exact total
without the disk scan bound. Totals count matching documents before duplicate
consolidation. Ordinary queries keep their previous total calculations.

Send peer-compatible words and apply user conditions after peer retrieval.
When duplicate peers provide different authors, keep the retained row's author.
A peer row must show a required phrase in its title or snippet when page checks
are disabled. Eligible fetched page text can also confirm it. A snippet can
show a different passage. Web rows use their visible title and snippet. Reject
a visible negative condition. A kept row does not prove that the condition is
absent from an unchecked body. Use the same text matcher for each source.

Include the new conditions in cache and continuation identities. Label
lower-bound totals on human search pages and in the YaCy response header. Keep
the YaCy JSON and RSS body shapes unchanged.

## Alternatives considered

- Add phrase positions to the index. Existing indexes would need a rebuild.
- Trust an all-word match as phrase proof. It can admit a different word order or
  words from separate fields.
- Require negative phrases to be absent from every remote page. Some sources
  expose only a title and snippet. This would reject all such rows.
- Scan every matching document to count phrase results. A frequent phrase can
  make the count dominate response time. Confirmed lookahead bounds this work.

## Consequences

Existing indexes remain usable without a schema change. Some precomposed and
decomposed forms remain separate in candidate analysis, and their equivalence
requires a new index mapping. Phrase checks can read full stored documents. A
stop-word-only phrase can scan the complete index. The search budget can
therefore end before the scan completes.

On 20,000 synthetic disk documents, a frequent phrase returned ten rows after
11 document loads. Its p50 was 11.336 ms and its p95 was 30.470 ms. The
ordinary query loaded ten documents, with p50 10.716 ms and p95 56.526 ms.
Each case used nine samples, so p95 was the maximum. A stop-word-only phrase
with ten sparse matches loaded all 20,000 documents. Its p50 was 486.605 ms
and its p95 was 547.634 ms. These measurements do not predict production time.

## Research

- [YaCy QueryGoal](https://github.com/yacy/yacy_search_server/blob/master/source/net/yacy/search/query/QueryGoal.java)
- [YaCy Tokenizer](https://github.com/yacy/yacy_search_server/blob/master/source/net/yacy/document/Tokenizer.java)
- [YaCy Word](https://github.com/yacy/yacy_search_server/blob/master/source/net/yacy/kelondro/data/word/Word.java)
- [Bleve query documentation](https://blevesearch.com/docs/Query/)
- [Using Additional Indexes for Fast Full-Text Search of Phrases That Contain Frequently Used Words](https://arxiv.org/abs/1801.09079)

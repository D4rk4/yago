# 0104. Preserve useful crawl text

Date: 2026-12-26

## Status

Accepted

## Context

The intake gate refused short reference text and structured pages before storage.
Word length, symbols, and dictionary coverage do not establish that a page is junk.
Repetition can also occur in useful tables and timelines.

## Decision

The web-page gate refuses pages without useful text or metadata. It also refuses
dominant placeholder text and dominant periodic repetition. A repeated run must
contain at least eight words and four contiguous copies. The run must contain
more than two thirds of the word characters. The gate does not refuse a page
only for short text, symbols, or missing dictionary words. Word repetition
checks skip unsegmented scripts. Parsed document formats bypass the gate.

A nonblank title, heading, or image admits a page without extracted words. An
empty render cannot replace a stored page with text while the gate is enabled.
Intake processes other deliveries before empty renders in each microbatch.
Observation history settles an empty render that predates a completed observation.
The node refuses a newer empty render when its stored document has text. A retry
in the first group retries the empty-render group.

Repeated five-word phrases reduce the existing content-quality score of a text
with at least 20 words. A shorter text has no score. The reduction has no effect
when another factor already gives the lowest score. Other soft signs retain their
existing calculation. The score uses the existing quality
weight once. A zero weight disables its ranking effect. A refusal leaves an
existing document and its index entry unchanged.

Fixed-label counters record refusal rules and score-reduction causes. Causes can
overlap. The counters do not contain URLs. A completed delivery can count again
after an acknowledgment failure and retry.

## Alternatives considered

- Keep the former word and repetition limits. They remove useful short pages.
- Refuse every repeated template. Useful structured pages also contain templates.
- Add another ranking penalty. It would count the same evidence twice.
- Use full DOM text whenever extraction is short. Navigation can then enter the index.

## Consequences

Some nonperiodic spam remains admissible. Some useful structured pages receive a
soft reduction. A synthetic station table scores below one admitted spam control.
At the default quality weight, its factor is about 18% below a clean score.
The former gate refused both examples. This overlap does not establish a safe
quality threshold for all pages.

The hard check can miss a repeated block when repetition inside the block
selects a different period. A synthetic 17-word example is admitted with
unknown evidence and a neutral score of 0. A synthetic 60-word example is
admitted with a repetition fraction of 0.828571 and a score of -0.657143.
The latter example records the repetition reduction cause. A missed block does
not always receive a soft reduction.

Two source URLs can store the same document. One microbatch can contain a full
page from the first source and an earlier empty render from the second source.
The node then refuses the empty render without an observation record. A removal of
the second source that is older than the empty render can arrive later. That
removal deletes the full page until the next crawl stores it again.

The gate can be disabled with the existing setting. A disabled gate permits an
empty render with metadata to replace stored text. A first refusal creates no
refresh schedule. Recovery requires a new fetch and an available URL. Stored
quality evidence remains unchanged until a subsequent full fetch updates it.
A not-modified observation supplies no new text evidence. No separate reindex is
necessary.

## Evaluation

A synthetic disk-index test used 34 documents and 22 queries. The earlier gate
admitted 5 documents and preserved 14 of 51 judged positive pairs. Its NDCG@10
was 0.22673. This gate admitted all 34 documents and preserved all 51 pairs.
Its NDCG@10 was 0.89524. The test corpus is not a production sample.

| Synthetic controls | Earlier gate | This gate |
| --- | ---: | ---: |
| Useful pages refused | 13 of 13 | 0 of 13 |
| Junk pages refused | 11 of 11 | 11 of 11 |

A local MIRACL passage test measured 75,329 English and 113,623 Russian items.
The earlier gate refused 14,003 English and 54,549 Russian passages. This gate
refused 2 English passages and no Russian passages. Among admitted passages,
11,801 English and 43,004 Russian passages had at least one score-reduction
cause. Causes can overlap. These are passages, not full pages. The rates do not
estimate production page rates. The unchanged function-word factor reduced
38,129 Russian passage scores and 646 English passage scores.

A synthetic CPU comparison measured the gate and quality analysis together.
Eight alternating runs used 50, 1,000, and 20,000 words per input. The candidate
median was lower for both measured input families at each size. The separate
effects of the ASCII fast path and removed rules were not measured.

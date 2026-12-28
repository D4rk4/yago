# 0110. Keep unmeasured candidate evidence unknown

Date: 2026-12-28

## Status

Accepted

## Context

The stored evidence pass initially inspected ten local candidates before lexical
ranking. It could inspect more candidates when a relaxed tail needed evidence.
Other local candidates could carry only a title and a lead. The ranking path
treated that projection as complete text. It also wrote proximity zeros for rows
whose positions were not measured. A learned model could treat these values as
measured evidence.

A strict index match does not prove exact surface coverage. Analyzer stemming,
stop words, and fuzzy recovery can change the terms that matched. A later page
read supplies snippets after ranking and cannot repair the earlier model input.

## Decision

Inspect the first 30 local candidates in groups of ten. When fewer than ten rows
are proven and relaxed candidates remain, inspect further groups up to 50. The
request context can stop inspection sooner. Keep already proven rows and safe
strict tail rows. Do not admit an unproven relaxed row.

Keep coverage and proximity unknown when a local document was not measured. For
its lexical key, use the larger of its normalized retrieval key and its
visible-text blend. This fallback floor does not fall below that row's retrieval key. It is
not a lower bound on full-document proximity. It does not preserve the order of
every measured and unmeasured pair. Do not write the partial-text values as known
model signals.

Keep text signals with the selected payload during reciprocal-rank and origin
fusion. Other source and reputation signals can still combine. Near-copy cluster
members continue to share text evidence as an accepted approximation. A cluster
keeps the best member's score.

Use a neutral missing-value policy for serving, explanation, and promotion of
both model families. Keep legacy snapshot bytes and the direct legacy model
contract unchanged. Training and promotion use the same evidence stages as
serving. Existing snapshots remain readable, but their order can change.
Retrain and evaluate models that learned from the earlier zero-filled evidence.

## Alternatives considered

- Keep the normalized retrieval key alone for unmeasured rows. This avoided a
  partial-text signal, but the selected fallback scored higher on the short
  selection set at depth 30.
- Use the mean measured lexical value. The smaller exploratory sample did not
  show a benefit over the retrieval-key rule at depth 30.
- Inspect 20, 50, or 100 rows. The paired long-page selection favored 30 over
  20. The interval for 50 over 30 included zero. Depth 100 had much higher cost
  and could enter a separate complete-pool rescore path.
- Store term vectors. The mapping requires an index rebuild. A synthetic index
  with vectors used 8,410,552 bytes instead of 4,217,387 bytes.
- Use passage reads or score-gap extension. The measured passage path still read
  full documents. Neither alternative improved the exploratory quality result
  enough to select it.

## Consequences

The index and snapshot formats do not change. No index rebuild is required.
The node can read up to 20 more full documents on the normal evidence path.
Long documents increase latency and deadline pressure. A canceled inspection
can leave later safe candidates without measured text evidence.

The existing complete-pool proximity rescore runs only when inspection reaches
the end and positions were requested. The larger initial depth makes more small
pools eligible. In a 600-query, 20-candidate probe, this changed order for 589
queries. NDCG@10 was 0.225649 with the rescore and 0.216039 without it. This
conditional probe does not establish full-corpus search quality.

The selection used 300 English and 300 Russian judged queries per corpus, with
two interleaved rounds. At depth 30, the fallback floor improved combined
synthetic-long NDCG@10 over depth 20 by 0.003228. Its paired 95% interval was
[0.000074, 0.006795]. The depth 50 interval over 30 included zero.

One separate confirmation used 908 judged queries. Combined short-passage
NDCG@10 changed by -0.000318, with a paired 95% interval of
[-0.004424, 0.003764]. Combined synthetic-long NDCG@10 changed by +0.006254,
with an interval of [0.002307, 0.010306]. Long-page p95 increased from 39.373
ms to 100.003 ms. Timeouts increased from zero to 43 of 908 runs. Each run used
a 100 ms evidence-stage context budget. Later lexical work could continue past
that budget. These measurements do not establish end-to-end search latency or
short-page noninferiority. The candidate-restricted pool and passage judgments
also limit the relevance and recall conclusions.

## Research

- [XGBoost: A Scalable Tree Boosting System](https://arxiv.org/abs/1603.02754)
- [Drowning in Documents: Consequences of Scaling Reranker Inference](https://arxiv.org/abs/2411.11767)
- [Bleve index mapping](https://blevesearch.com/docs/Index-Mapping/)

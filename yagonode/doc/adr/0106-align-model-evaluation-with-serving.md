# 0106. Align model evaluation with serving

Date: 2026-12-26

## Status

Accepted

## Context

Offline evaluation applied raw model scores as MMR relevance. Serving assigned
the destination slot's pre-model relevance. The two paths produced different
orders on the same candidates. Model scores can be negative and do not share a
scale with the unscored tail. MMR combines relevance and diversity on one scale.

Evaluation also removed cluster members before scoring. Serving scores first and
then selects the declared cluster representative. Evaluation requested 200 local
candidates. The first serving window requests 100 candidates and retains 50 rows
with one lookahead row. Unjudged candidates became zero-grade training examples.
The domain metric counted host names rather than registrable domains.

## Decision

Use the serving ranker for evaluation. Keep the destination-slot relevance rule.
Use one final-ranking path for serving, evaluation, and explanation. Retrieve 100
candidates for first-page evaluation. Retain 50 results and one lookahead result.
Calculate top-10 metrics and serving latency from this list. Explanation applies
that window before it returns ten rows.

Retrieve a separate list of at most 200 candidates for each held-out query.
Apply the same ranker and final-ranking policy to that list. Calculate Recall@100,
Recall@200, navigational MRR, and safety counts from the deep list. The deep list
can have a different first-page order. It does not represent the served first page.
Release each deep pool after the comparison arms rank it.

Apply the current denylist to the local pool. Use the same visible and lexical
evidence stages for training, serving, and explanation. Train preference pairs
only from explicitly judged clusters. An explicit zero remains a judgment.
Relevance metrics give unjudged rows zero gain and retain their positions. Report
the judged share of returned top-10 rows. Count registrable domains with the
public suffix list.

## Alternatives considered

- Use raw model scores for MMR. This mixes uncalibrated scores with the
  unscored tail and changes shipped serving behavior.
- Remove unjudged rows from relevance metrics. This hides their position in the
  displayed list. The judged share exposes the coverage of the current measure.
- Use one 200-candidate pool for every metric. Its tail can change the first
  page through site crowding. Separate pools preserve first-page and deep metrics.

## Consequences

Saved model and judgment formats do not change. The training report adds
`judged_share_at_10`. Recall keys retain their 100-row and 200-row meanings.
A complete short or empty retrieval is a valid measurement. An incomplete
retrieval refuses the proposal instead of reporting an available metric.
The first-page list and the deep list are read at different times. A page that
is deleted between the two reads can be present in the first-page list only. All
comparison arms use the same deep list. The evaluation does not refuse this case,
because a node that crawls changes its index continuously.
Fixed-pool model comparisons do not measure retrieval loss. The local training
pool does not measure peer or web retrieval or public recovery. When exact local
retrieval is empty, evaluation reports an empty pool. Serving can return recovered
local, peer, or web results. A frozen mixed-source replay measures ranking on
that pool only.

A three-row synthetic replay gave NDCG@10 of 1.00000 offline and 0.95583 in
serving for both model families before this change. Both paths give 0.95583 after
this change. This sample does not predict production quality. A second synthetic
fixture used 40 documents and the same raw pool. Before the evidence correction,
NDCG@10 was 0.30103 offline and 0.00000 in serving. Both paths give 0.00000 after
the correction, with and without each model family.

An on-disk index test used 20,000 synthetic documents and 120 synthetic queries.
The operating system page cache was warm. The test measured retrieval only.
Two runs took 4.45–4.64 seconds with the corrected separate pools and an empty
denylist. The same runs took 5.75–6.08 seconds with the prior separate pools.
The original single-pool policy took 7.60–7.64 seconds. A second fixture with a
different word distribution took 7.90 seconds with the corrected pools. The
original policy took 7.79 seconds on that fixture. Thus the cost depends on the
corpus. These synthetic results do not predict production latency.

## Research

- [The use of MMR for diversity-based reranking](https://www.cs.cmu.edu/afs/cs/Web/People/jgc/publication/MMR_DiversityBased_Reranking_SIGIR_1998.pdf)
- [NIST: Retrieval evaluation with incomplete information](https://www.nist.gov/publications/retrieval-evaluation-incomplete-information)
- [Go public suffix package](https://pkg.go.dev/golang.org/x/net/publicsuffix)

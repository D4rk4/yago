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

Train preference pairs only from explicitly judged clusters. An explicit zero
remains a judgment. Relevance metrics give unjudged rows zero gain and retain
their positions. Report the judged share of returned top-10 rows. Count
registrable domains with the public suffix list.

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
Fixed-pool model comparisons do not measure retrieval loss. The local training
pool does not measure peer or web retrieval. A frozen mixed-source replay
measures ranking on that pool only.

A three-row synthetic replay gave NDCG@10 of 1.00000 offline and 0.95583 in
serving for both model families before this change. Both paths give 0.95583 after
this change. This sample does not predict production quality. An on-disk index
test used 20,000 synthetic documents and 120 synthetic queries. The operating
system page cache was warm. The test measured retrieval only. Retrieval took
5.67–5.98 seconds with separate pools and 7.38–7.68 seconds with the prior pool.

## Research

- [The use of MMR for diversity-based reranking](https://www.cs.cmu.edu/afs/cs/Web/People/jgc/publication/MMR_DiversityBased_Reranking_SIGIR_1998.pdf)
- [NIST: Retrieval evaluation with incomplete information](https://www.nist.gov/publications/retrieval-evaluation-incomplete-information)
- [Go public suffix package](https://pkg.go.dev/golang.org/x/net/publicsuffix)

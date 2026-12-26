# 0100. Allow interactive search 4.5 seconds

Date: 2026-12-26

## Status

Accepted

This decision supersedes
[ADR-0091](0091-allow-interactive-search-3-6-seconds.md).
It amends the time budget in
[ADR-0084](0084-supplement-incomplete-primary-search-with-bounded-web-results.md).

## Context

A swarm search can need two peer rounds. Page proof also needs time after the
swarm returns. The former 1,300-millisecond swarm limit did not leave time for
two 1,200-millisecond peer calls. The former 3.6-second interactive deadline
constrained the primary stage and page proof.

## Decision

The total interactive search deadline is 4.5 seconds, including admission
waiting. The web provider budget is also 4.5 seconds and remains within the
request deadline. Cooperative work stops 50 milliseconds before that deadline.
A shorter caller deadline still applies.

The exact local-plus-swarm and peer-evidence primary stage has a maximum budget
of 4,100 milliseconds when the eligible web fallback stage is active. Its work
is subject to the remaining caller and interactive budgets. Conditional web
supplementation decides after at most 600 milliseconds. If primary work is
still pending, web retrieval starts beside it rather than stopping it.
`Always` mode starts web retrieval beside the primary stage.

The default aggregate swarm timeout is 2,500 milliseconds. One peer call keeps
its 1,200-millisecond default. Its default wire `time` remains 1,000 milliseconds.
The page-proof stage has a 1,000-millisecond budget. The node still reserves
100 milliseconds for assembly and at least one second for conditional web work
when the caller deadline permits.

## Alternatives considered

- Retain the former limits. Two swarm rounds and page proof cannot use their
  full budgets within them.
- Increase the peer-call timeout instead. The second round would still need
  time of its own.

## Consequences

A slow search can occupy an execution slot longer. A client with a shorter
deadline can stop before the answer. Fast searches can return when their work
completes. An installation with an explicit `YAGO_SEARCH_REMOTE_TIMEOUT` value
keeps that value until the operator changes it. The default does not replace a
saved operator setting.

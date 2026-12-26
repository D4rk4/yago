# 0101. Prove peer rows with the page text at every search depth

Date: 2026-12-26

## Status

Accepted

## Context

A peer can return a relevant page without enough evidence in its title or URL.
Index abstracts do not prove that the query words occur together. Previously,
Tavily search used page proof only at the `advanced` depth. The page stage
selected at most three rows and had a 200-millisecond budget.

## Decision

Every Tavily search depth uses `verify=ifexist`. The portal and YaCy search use
the same bounded peer-evidence filter. The denylist runs before the page stage,
so the node does not fetch a denied host's page for peer evidence.

The filter first keeps local rows and peer rows with sufficient visible
evidence. When fewer than 10 rows are kept, it selects at most 10 minus the
number kept for page proof. It selects no pages when 10 or more rows are kept.
The complete page stage has a 1,000-millisecond budget. At most 40 page fetches
run concurrently across the process. This limit lets four parallel searches
fetch 10 pages each. A shorter caller deadline still applies.

Page text must satisfy the existing content-word evidence quorum. A matching
page supplies a bounded snippet that contains the evidence span. An unmatched
or unavailable page does not admit its row. The filter removes unproven rows
before local recovery and web-result fusion.

`YAGO_PEER_SNIPPET_FETCH` continues to control network fetches. The guarded
egress client, 1 MiB page limit, and bounded page cache do not change.
`verify=false` does not fetch pages. `verify=cacheonly` uses cached page text
and does not fetch pages.

## Alternatives considered

- Use only title and URL evidence. This rejects pages with useful body text.
- Trust index abstracts as proof. They do not prove the query words occur
  together.
- Fetch pages for every row. This increases network work without a fixed bound.

## Consequences

Default Tavily searches can admit peer rows proved by page text. They can also
make more guarded outbound page requests than before. The existing switch can
disable those requests. Page failures do not establish relevance. The Tavily
response shape and peer wire format do not change.

# 0102. Request pages from stored links

Date: 2026-12-26

## Status

Accepted

## Context

The crawler fetched almost only pages that the node already had. The node stores
the targets of the links in its documents, but nothing requested those targets.
On the measured node, the crawler had never fetched almost all known targets.

The refresh of stored pages alone can use the complete crawl rate. Discovery
therefore needs its own share of the queue.

## Decision

An optional sweep runs each minute. It adds automatic discovery orders until 64
of these orders wait in the queue. Web and swarm seeds count toward this limit.

The sweep visits the origins of the stored link targets in key order. One visit
requests at most one page:

- The first request for an origin is its root page.
- Later visits read at most 64 targets after the stored position of the origin.
- A target with a followed link from another host comes first. If there is none,
  the sweep uses the first target with a followed link.
- The sweep skips each page that the crawler already fetched.

One sweep visits at most 256 origins. An origin without more targets rests for 24
hours, and then starts again from its first target. Each new start changes
between two orders. One pass prefers the links from other hosts. The next pass
uses the followed targets in key order. The positions survive a restart.

Each order fetches one page and follows no links. The links of that page become
new targets. The queue rules do not change. They already give one lease in four
to orders that are not refresh orders.

The crawler applies its link rules to the start page of each automatic discovery
order that is not a refresh. An order without an accepted page ends without a
fetch.

`YAGO_LINK_DISCOVERY_CRAWL` turns on the sweep. The default is off, because a new
node must not crawl the web without a request from its operator.

## Alternatives considered

- Follow links from refresh orders. One refresh can then start a crawl without a
  limit for each host.
- Order the targets by the number of incoming links. This needs a separate index,
  and published crawl studies found that number a weak order.
- Use only the capacity that refresh leaves. Refresh can leave none.

## Consequences

Refresh can lose up to one quarter of its leases. Each new page later needs its
own refresh. A manual crawl shares its leases with the discovery orders.

While the setting is on, the queue almost always has work. With the default DHT
gates, a node with active crawls does not send its index to peers. The operator
can permit this distribution with `YAGO_DHT_ALLOW_WHILE_CRAWLING`.

A page that fails is requested again only after its origin starts again. A new
target before the stored position waits for the same time. A preferred page that
always fails cannot hold back the targets before it, because the next pass has no
preference. The effect on a
production node is not measured.

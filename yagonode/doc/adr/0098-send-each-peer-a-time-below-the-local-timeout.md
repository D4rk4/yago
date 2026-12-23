# 0098. Send each peer a time below the local timeout

Date: 2026-12-23

## Status

Accepted

## Context

`baseRemoteSearchRequest` (`peer_search_transport.go:12-30`) sent `Time = perPeerTimeout` in milliseconds (1200 by default) while this node cancels the same call at `perPeerTimeout`. A peer that uses its whole allowance cannot answer in time: connect, transfer, and parse have no time left.

Java YaCy applies `maxtime = min(3000, time)` to its final wait for results (`search.java L342`). The index scan is not bounded by `time`. A yago peer uses the value as its own deadline (`documentsearch/remote_search_limits.go`) and answers with an empty result at that deadline.

R1.md section Q3 shows yago sends `time=1200` and cancels at 1200 ms, leaving no network margin.

## Decision

One named constant: the network margin, 200 ms (`peerSearchNetworkMargin`).

Sent `time` = per-peer timeout minus the margin. When the per-peer timeout is not larger than the margin, send the per-peer timeout unchanged (the value stays positive and never exceeds the timeout). The per-peer timeout is an operator setting (`node_config.go:404`), so the value is derived, not fixed.

Every request shape built through `baseRemoteSearchRequest` gets the same value (primary, abstract, secondary). No other place sets `Time`.

The local per-peer timeout, the overall timeout, and every other request field do not change.

No setting, no environment variable.

## Alternatives considered

- **No margin (current)**. Rejected. Late answers are wasted; a peer using its full allowance cannot arrive before the cancel.
- **Percentage margin (for example 90 percent)**. Rejected by the operator. The round-trip cost does not grow with the timeout, so a fixed margin is the correct design.
- **Larger margin (300 ms)**. Rejected. Less search time for every peer with no measurement that requires it.
- **Setting**. Rejected. No operator need shown.

## Consequences

A Java peer that waits for results now answers about 200 ms before this node cancels the call. A yago peer that needs between 1000 ms and the old limit now answers empty, where before its answer had no time to arrive. A cold connection to a distant peer can still need more than the margin. The number of answers gained is not measured. The fan-out outcome log of this release makes the measurement possible.
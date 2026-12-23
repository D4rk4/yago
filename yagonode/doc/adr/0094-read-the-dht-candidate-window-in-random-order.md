# 0094. Read the DHT candidate window in random order

Date: 2026-12-23

## Status

Accepted

## Context

The node selects DHT search targets per query word and per vertical partition. For each position it sorts eligible peers by DHT distance, keeps a candidate window, then picks `redundancy` (3) peers. The candidate window was `candidateRedundancy = max(maxPeers 16, redundancy 3) = 16` (`dht_search_targets.go:100-106`). This meant the node wrote the index to the 3 nearest peers and read from a random 3 of the 16 nearest, so the peers it asked were often not the holders.

Simulation with the real selector (one-word query, 2000 trials) gave these holders-covered counts out of 16 partitions:

| Eligible peers | Window 16 (before) | Window 3 | Window 5 (this change) |
|---|---|---|---|
| 30 | 14.66 | 16.00 | 15.16 |
| 75 | 9.00 | 16.00 | 11.27 |
| 150 | 5.68 | 16.00 | 9.64 |
| 300 | 3.38 | 16.00 | 9.57 |

At 75 eligible peers window 16 asked 16 distinct peers and only 9.0 of them held the word. Window 3 asked exactly the 3 nearest and always got a holder (16.0), but every query for that word asked the same peers, concentrating load. Window 5 with random order still covers 11.27 of 16 partitions at 75 peers, but the 3 picks per partition vary across queries, spreading load off the 3 holders (each holder is probed on 60 percent of queries instead of 100 percent).

Java YaCy uses `window = redundancy` (3) and asks all picks of all words (up to 49 DHT peers plus 24 extra). The Java per-position random pick only engages when health derating drops picks below the window (UNVERIFIED at runtime). Yago cannot match Java's fan-out without a new call budget.

## Decision

The search candidate window is a named constant 5 (`dhtSearchCandidateWindow`). The effective window is the larger of that constant and the redundancy. It no longer depends on `maxPeers`.

The order of the peers returned for one position is uniformly random in every case, including when the window holds no more peers than the redundancy. The existing random source seam (`randomTargetIndex`, `crypto/rand` by default) is used. A random source error is still returned as an error.

`partitionAwareSearchPeers` and the rest of the selection stay as they are.

The outbound index transfer target selection does not change. Its tests are left untouched and remain green.

No setting, no environment variable.

## Alternatives considered

- **Window 16 (current)**. Rejected. Asks peers that do not hold the word; at 300 eligible peers only 3.38 of 16 partitions have an asked holder.
- **Window 3 without random order** (set window = redundancy). Rejected. Same peers for every query, no load balance.
- **Window = redundancy with random order**. Rejected. The operator decided window 5; the arithmetic hit probability under 90 percent availability drops from 0.999 (window 3) to 0.964 (window 5), a small loss that buys load spread and guarantees at least one holder is asked.
- **Random order only inside the pick step**. Rejected. The existing `dhttarget.chooseTargets` returns all candidates in distance order when candidates <= redundancy. A second shuffle after that step makes the order random in all cases.

## Consequences

Fewer distinct peers share the read load than with window 16, more than with window 3. Multi-word queries stay limited by the 16-peer cap. This is not Java parity — Java asks more peers and adds extra non-DHT peers. The cap of 16 remains a separate concern.
# viaq v1 baseline report

Review artifacts for `../viaq-v1.json`. Measured 2026-12-01 on a fresh
OpenShift 4.22.22 cluster with two m7i.xlarge workers (`ip-10-0-1-87`,
`ip-10-0-1-154`), with rungs running in parallel, one per node. The loader was
the Go cluster-logging-load-client built from load-client PR #48. Pacing was
exact on every rung.

| File | What it is |
|---|---|
| `ceiling-ladder-results.json` | single-container ladder that set the 12,000 lps ceiling |
| `horizontal-sweep-results.json` | a separate 10–80 loader sweep at the ceiling |
| `regression-*.png` | Theil–Sen fits from the regenerate run that wrote `viaq-v1.json` |

## Ceiling ladder (single loader)

The ladder ran in waves of two rates, one per node.

| Rate (lps) | Node | Sent | Received | Loss | CPU-seconds | Mem mean (MiB) |
|---|---|---|---|---|---|---|
| 1,000 | -87 | 120,000 | 120,000 | 0% | 11.3 | 190 |
| 2,000 | -154 | 240,000 | 240,000 | 0% | 21.2 | 197 |
| 4,000 | -87 | 480,000 | 480,000 | 0% | 57.3 | 281 |
| 8,000 | -154 | 960,000 | 960,000 | 0% | n/a | 360 |
| 10,000 | -87 | 1,200,000 | 1,200,000 | 0% | 147.4 | 438 |
| 12,000 | -154 | 1,440,000 | 1,440,000 | 0% | 158.1 | 494 |
| 14,000 | -87 | 1,680,000 | 1,631,139 | 2.91% | 204.5 | 509 |
| 16,000 | -154 | 1,920,000 | 1,851,848 | 3.55% | 207.5 | 636 |

Ceiling: **12,000 lps**, the highest rate below the first rate over 1% loss.
The previous cluster held 14,000 lps at 0.49% loss. See the caveats: on this
cluster 12k ran on the faster node and 14k on the slower one.

## Regenerate run (the committed baseline)

Fixed rung, 1,000 lps, 3 repetitions: no loss, median **10.3 CPU-seconds**,
median time-to-consume 134 s.

Sweep at 12,000 lps total, in shuffled order
(`BENCHMARK_ORDER_SEED=1796139606593413835`): no loss at any loader count.

| Loaders | Node | CPU-seconds | Mem mean (MiB) | Time to consume |
|---|---|---|---|---|
| 10 | -87 | n/a | 548 | 140.8 s |
| 20 | -87 | 178.3 | 643 | 146.3 s |
| 30 | -154 | n/a | 484 | 168.5 s |
| 40 | -87 | 180.2 | 462 | 175.2 s |
| 50 | -154 | 162.1 | 436 | 248.7 s |
| 60 | -87 | 181.1 | 504 | 268.8 s |
| 70 | -154 | n/a | 450 | 206.5 s |
| 80 | -154 | 164.6 | 359 | 420.1 s |

### Collector CPU (total per rung)

![Collector CPU-seconds vs loaders](regression-cpuSeconds.png)

### Collector memory (mean)

![Collector memory mean vs loaders](regression-memMean.png)

### Time to consume

![Time to consume vs loaders](regression-timeToConsumeMs.png)

## Caveats

**The two nodes run at different clock speeds.** Both are m7i.xlarge with the
same Xeon Platinum 8488C, but `-154` ran at about 3.65 GHz and `-87` at about
3.20 GHz (AWS host turbo). The collector does the same work on both, and the
slower node needs about 13% more CPU-seconds for it: at 12,000 lps, ~180 on
`-87` and ~162 on `-154`. Multiplying by clock speed brings the two within
0.5% of each other.

**The CPU curve's slope comes from that offset, not from loader count.**
Three sweep rungs have no CPU-seconds (Thanos timed out from the test
workstation when the rung started), so the curve has 5 points. The three on
the slow node happen to be low loader counts (20, 40, 60) and the two on the
fast node high ones (50, 80). That makes the fitted slope -0.09 CPU-seconds
per loader. The points sit in two clusters, one per node.

**The ceiling may partly reflect node speed.** Parallel ladder waves put
adjacent rates on different nodes: 12k on the fast node, 14k on the slow one.

**Time-to-consume varies widely**, from 141 s to 420 s. The 80-loader rung
came within 0.1 s of the receiver's limit (the 120 s emission window plus a
5-minute drain wait).

Planned fixes, not in this baseline:

1. Gate on CPU-seconds × clock speed, sampling the clock in each rung's pod.
2. Give each node its own ladder and use the lowest per-node ceiling.
3. Read CPU-seconds from Prometheus history after each rung, so a Thanos
   timeout delays the measurement instead of losing it.

Until then, compare gate runs against this baseline with care: a gate run on
nodes with different clock speeds will see CPU differences of this size that
are not regressions.

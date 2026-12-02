# viaq v1 baseline report

Review artifacts for `../viaq-v1.json`. Measured 2026-12-01 on a fresh
OpenShift 4.22.22 cluster with two m7i.xlarge workers (`ip-10-0-1-90`,
`ip-10-0-1-135`), using `make test-benchmark` followed by
`BENCHMARK_REGENERATE_BASELINE=true make test-benchmark-regression`, with
default settings. The loader was `quay.io/openshift-logging/cluster-logging-load-client:latest`.
Pacing was exact on every rung, and every rung recorded its CPU.

CPU is gated as **gigacycles**: total collector CPU-seconds from loader
release until the receiver had every record, times the node's clock speed in
GHz. Nodes of one instance type can run at different turbo frequencies, and
gigacycles stay comparable across them where CPU-seconds do not. For reading,
the tables show CPU as **cores**, the average cores used over the 120 s load
window (CPU-seconds ÷ 120) at the node's own clock, next to that clock speed.
Memory is in MiB.

## Records and bytes

Each record is one log line of about **108 bytes** as the loader writes it to
stdout: a message drawn from 12 weighted level-detection templates (87
characters on average, 43–105), plus ` loader=<id> seq=<n>` and a newline. The
kubelet adds a CRI-O prefix of about 40 bytes (timestamp, stream, flag), so
the collector reads about **148 bytes per line** from disk.

| Rung | Records | Stdout | Read from disk |
|---|---|---|---|
| 1,000 lps for 120 s | 120,000 | ~12 MiB | ~17 MiB |
| 12,000 lps for 120 s | 1,440,000 | ~149 MiB | ~203 MiB |
| 16,000 lps for 120 s | 1,920,000 | ~199 MiB | ~271 MiB |

At 16,000 lps that is about 1.7 MB/s of log text, or about 2.4 MB/s of log
file. These are input sizes; the normalized records the collector sends on
are larger and were not measured.

| File | What it is |
|---|---|
| `ceiling-ladder-results.json` | per-node single-container ladders that set the ceiling |
| `horizontal-sweep-results.json` | a separate 10–80 loader sweep at the ceiling |
| `regression-*.png` | Theil–Sen fits from the regenerate run that wrote `viaq-v1.json` |

## Ceiling ladders (single loader, one ladder per node)

Both nodes climbed the full default ladder in parallel. Neither lost a record
at any rate, so the ceiling is **at least 16,000 lps**, the top of the ladder.
It is a lower bound, not a measured limit.

| Rate (lps) | `-135` cores | `-135` GHz | `-135` Gcycles | `-90` cores | `-90` GHz | `-90` Gcycles |
|---|---|---|---|---|---|---|
| 1,000 | 0.09 | 3.51 | 36.6 | 0.08 | 3.71 | 36.3 |
| 2,000 | 0.20 | 3.42 | 80.8 | 0.18 | 3.74 | 79.6 |
| 4,000 | 0.40 | 3.77 | 182.5 | 0.43 | 3.66 | 189.6 |
| 8,000 | 0.86 | 3.77 | 389.1 | 0.86 | 3.67 | 379.4 |
| 10,000 | 1.09 | 3.77 | 492.3 | 1.06 | 3.77 | 481.1 |
| 12,000 | 1.27 | 3.78 | 575.8 | 1.33 | 3.73 | 596.5 |
| 14,000 | 1.51 | 3.78 | 683.8 | 1.53 | 3.71 | 679.5 |
| 16,000 | 1.73 | 3.79 | 786.1 | 1.81 | 3.58 | 777.9 |

CPU scales linearly with rate: about 0.11 cores per 1,000 lps at these clock
speeds (49 gigacycles per 1,000 lps), or roughly 400,000 cycles (~108 µs at
3.75 GHz) per record.

## Regenerate run (the committed baseline)

Fixed rung, 1,000 lps, 3 repetitions: no loss, median **36.8 gigacycles**
(36.4–37.0), or 0.082 cores at 3.76 GHz.

Sweep at 16,000 lps total, in shuffled order
(`BENCHMARK_ORDER_SEED=1796170272088184681`): no loss at any loader count.

| Loaders | Node | Cores | GHz | Gcycles | Mem mean (MiB) | Time to consume |
|---|---|---|---|---|---|---|
| 10 | -90 | 1.75 | 3.70 | 777.5 | 688 | 139.5 s |
| 20 | -135 | 1.76 | 3.66 | 771.2 | 520 | 206.6 s |
| 30 | -90 | 1.76 | 3.62 | 764.1 | 508 | 171.8 s |
| 40 | -135 | 1.73 | 3.80 | 787.3 | 608 | 174.9 s |
| 50 | -135 | 1.76 | 3.70 | 780.8 | 574 | 208.4 s |
| 60 | -90 | 1.77 | 3.63 | 771.4 | 548 | 236.0 s |
| 70 | -90 | 1.77 | 3.61 | 767.2 | 569 | 239.5 s |
| 80 | -135 | 1.77 | 3.74 | 795.8 | 526 | 214.5 s |

The CPU fit is flat: slope +0.08 gigacycles per loader (about 0.7% across the
10–80 range, or 0.0002 cores per loader), with a residual spread of
9.6 gigacycles (1.2%). Adding loaders
at a constant total rate costs the collector essentially nothing extra.

### Collector CPU

The plot shows the gated gigacycles as cores at a fixed 3.5 GHz reference
clock (gigacycles ÷ 120 s ÷ 3.5), so the fitted line still matches the points.
That reads slightly higher than the tables' cores, which use each node's own
3.6–3.8 GHz clock. The y-axis spans only 1.82–1.90 cores, which makes the line
look steeper than it is.

![Collector CPU cores vs loaders](regression-cpuGigacycles.png)

### Collector memory (mean)

![Collector memory mean vs loaders](regression-memMean.png)

### Time to consume

![Time to consume vs loaders](regression-timeToConsumeMs.png)

## Caveats

**The ceiling depends on the nodes' clock speed.** Both workers here ran at
3.6–3.8 GHz under load and held 16k. Earlier clusters with a slower node
(about 3.2 GHz) lost 2.9% at 14k (ceiling 12k) and 0.49% at 14k (ceiling
14k). Gate runs use the baseline's ceiling of 16k, so on a cluster with a
slower node the sweep may lose records and fail the gate's zero-loss check
for reasons that are environmental, not a regression.

**Time-to-consume varies widely**, from 140 s to 240 s in the sweep, with no
consistent dependence on loader count or node. It is the noisiest of the
three curves.

**Thanos timed out from the test workstation three times** during the run.
Each time, the CPU read was retried from Prometheus history at the end of the
suite and recovered, so no rung is missing CPU.

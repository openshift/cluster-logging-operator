# viaq v1 baseline report

Review artifacts for `../viaq-v1.json`. Measured 2026-11-30 on OpenShift
4.22.22, across both m7i.xlarge workers (`ip-10-0-1-52`, `ip-10-0-1-159`),
with the Go cluster-logging-load-client. Pacing was exact on every rung.

This baseline predates the `cpuSeconds` metric and the shuffled sweep order.
The CPU plot below shows the old window-averaged `cpuMean`. The gate on this
branch expects `cpuSeconds` curves, so the baseline must be regenerated before
the gate can run.

| File | What it is |
|---|---|
| `ceiling-ladder-results.json` | single-container ladder that set the ceiling |
| `horizontal-sweep-results.json` | a separate 10–80 loader sweep at the ceiling |
| `regression-*.png` | Theil–Sen fits from the regenerate run that wrote `viaq-v1.json` |

## Ceiling ladder (single loader)

| Rate (lps) | Sent | Received | Loss | CPU mean (cores) | Mem mean (MiB) |
|---|---|---|---|---|---|
| 1,000 | 120,000 | 120,000 | 0% | 0.074 | 242 |
| 2,000 | 240,000 | 240,000 | 0% | 0.166 | 227 |
| 4,000 | 480,000 | 480,000 | 0% | 0.476 | 384 |
| 8,000 | 960,000 | 960,000 | 0% | 0.707 | 319 |
| 10,000 | 1,200,000 | 1,200,000 | 0% | 1.038 | 392 |
| 12,000 | 1,440,000 | 1,440,000 | 0% | 1.176 | 446 |
| 14,000 | 1,680,000 | 1,671,737 | 0.49% | 0.817 | 437 |
| 16,000 | 1,920,000 | 1,837,701 | 4.29% | 1.449 | 550 |

Ceiling: **14,000 lps**, the highest rung under the 1% loss threshold. The
interim sh-loader baseline reported at least 16k. That was an artifact: the sh
loader delivered only about 14.4k at its 16k rung.

## Horizontal sweeps (14,000 lps total, 10–80 loaders)

Both sweeps had zero loss at every loader count, with 1,680,000 sent per rung.
The plots show the regenerate run that wrote `viaq-v1.json`. Each point is one
rung, and the line is the Theil–Sen fit stored in the baseline.

### Collector CPU (mean)

![Collector CPU mean vs loaders](regression-cpuMean.png)

### Collector memory (mean)

![Collector memory mean vs loaders](regression-memMean.png)

### Time to consume

![Time to consume vs loaders](regression-timeToConsumeMs.png)

## Caveat: the curve slopes are partly run drift

Rungs run in increasing loader order. That ties loader count to elapsed time,
so anything that drifts during a run shows up as slope.

- In the regenerate run, CPU mean falls from 1.25 to 0.81 cores
  (slope -0.0065 cores per loader), and time-to-consume rises from 172 s to
  246 s.
- In the separate sweep, at the same configuration, CPU shows no trend: 0.66
  to 1.08 cores, scattered.

So the committed slopes come from one run and include its drift. They are not
a stable per-source cost. Before the gate is trusted, regenerate with the
rungs in shuffled order, or take the median of several sweeps.

The y-axis tick labels on the memory plot round to one significant figure
(4.5e8 shows as `5e+08`). The plotted points are correct.

# Benchmark suites

Three ginkgo suites exercise the viaq v1 container pipeline on a live cluster:

- `singlecontainer/` steps a single loader up through `BENCHMARK_RATES` and records CPU, memory and loss to find the throughput ceiling.
- `horizontal/` divides that ceiling across N loaders (`BENCHMARK_LOADERS`) and asserts loss stays within `BENCHMARK_MAX_LOSS_RATIO`.
- `regression/` gates a change against the committed baseline
  `baseline/viaq-v1.json` (see [Regression gating](#regression-gating)).

All are skipped unless `RUN_BENCHMARK_TESTS=true`. Every spec also carries the
ginkgo label `benchmark`: select the suites with `--ginkgo.label-filter=benchmark`
(`--label-filter=benchmark` with the ginkgo CLI) or exclude them from a broader
run with `'!benchmark'`.

Runs need **cluster-admin**: the collector runs as a privileged pod with
hostPath mounts of `/var/log/pods` and `/var/log/containers`, the test namespace
is labeled `openshift.io/cluster-monitoring=true`, and metrics are read from
thanos-querier with a service-account token.

## Running

The Makefile target runs both suites in order (single-container ladder first,
then the horizontal sweep) with the required image env vars and gating set:

    export KUBECONFIG=/path/to/kubeconfig
    make test-benchmark

Or invoke the suites directly:

    export KUBECONFIG=/path/to/kubeconfig
    export RELATED_IMAGE_VECTOR=quay.io/openshift-logging/vector:v0.54.0
    export IMAGE_VECTOR_RECEIVER=quay.io/openshift-logging/vector:v0.54.0-devel
    export RUN_BENCHMARK_TESTS=true
    go test ./test/benchmark/singlecontainer/ -v -timeout 2h
    go test ./test/benchmark/horizontal/ -v -timeout 2h

Run `singlecontainer` first: `horizontal` reads the ceiling from
`<repo-root>/test-output/benchmark/singlecontainer-results.json` unless
`BENCHMARK_CEILING` is set. With neither it fails naming `BENCHMARK_CEILING`.
Tuning variables (`BENCHMARK_*`) pass through to `make test-benchmark` from
your environment.

## Tuning (environment variables)

Every `BENCHMARK_*` setting below can also be set in the settings file
`test/benchmark/benchmark.env`, which the suites read before every run.
That is how a PR runs its benchmark with different settings in CI: edit the
file in the PR, and the change is reviewed with the code. Precedence is
environment variable, then the file, then the built-in default. The file is
committed with every setting commented out. Rules:

- One `KEY=VALUE` per line; blank lines, `#` comments, a leading `export `
  and quotes around the value are allowed.
- Only `BENCHMARK_*` tuning settings. `RUN_BENCHMARK_TESTS`,
  `BENCHMARK_REGENERATE_BASELINE` and `BENCHMARK_ENV_FILE` are rejected:
  whether to run, and whether to rewrite the baseline, come from the job.
- A misspelled or unknown key, a duplicate, or an invalid value is an error.
  The suites read their settings before checking `RUN_BENCHMARK_TESTS`, so a
  broken file also fails the ordinary `make test-unit` run.
- Each benchmark run logs the file it read and the settings that took effect.
- `BENCHMARK_ENV_FILE=<path>` reads a different file (it must exist).

Gate runs ignore the settings that describe what to measure (rates, sweep
rate and safety factor, loaders, payload seed, duration, message size) in
favour of the baseline's, logging a warning for most. `BENCHMARK_ORDER_SEED`
still applies, so a gate run can be replayed in the same order.

| Variable | Default | Meaning |
|---|---|---|
| `BENCHMARK_RATES` | `1000,2000,3000,4000,5000,6000,7000,8000,10000,12000,14000,16000` | records/sec rungs (singlecontainer) |
| `BENCHMARK_MESSAGE_BYTES` | `512` | approximate size of each rendered log line: templates are padded with a neutral ` pad=<filler>` field before the `loader=… seq=…` suffix (no level keywords, so level detection is unchanged); `0` leaves them unpadded (about 108 bytes); gate runs reuse the baseline's `messageBytes` |
| `BENCHMARK_RATE_STEP` | `2000` | after `BENCHMARK_RATES`, a node with no loss keeps stepping up by this much until it loses records; `0` stops at the end of the list |
| `BENCHMARK_SWEEP_SAFETY` | `0.2` | fraction the horizontal and regression sweeps back off from the measured ceiling (0.2 sweeps at 80% of it, rounded down to 100 lps); gate runs reuse the baseline's recorded `sweepRate` |
| `BENCHMARK_MAX_RATE` | `40000` | safety cap on that climb; a node that reaches it without loss reports its ceiling as a lower bound |
| `BENCHMARK_RUN_DURATION` | `2m` | emission window per rung |
| `BENCHMARK_SETTLE_DURATION` | `15s` | receiver count must be stable this long |
| `BENCHMARK_SAMPLE_INTERVAL` | `5s` | collector metrics sampling period |
| `BENCHMARK_MAX_LOSS_RATIO` | `0.01` | tolerated loss fraction |
| `BENCHMARK_LOADERS` | `10,20,30,40,50,60,70,80` | loader counts (horizontal); scales the number of log sources at constant aggregate rate, any comma list is accepted |
| `BENCHMARK_CEILING` | unset | explicit ceiling (lps), overrides the artifact |
| `BENCHMARK_SEED` | `1` | payload config seed |
| `BENCHMARK_ORDER_SEED` | fresh per run | seed for the shuffled loader-count order of the horizontal and regression sweeps; set it to replay a logged run |
| `BENCHMARK_NODES` | every ready, schedulable, untainted worker | comma-separated node names to run rungs on, one rung per node at a time (see below) |
| `BENCHMARK_LOAD_CLIENT_IMAGE` | `quay.io/openshift-logging/cluster-logging-load-client:latest` | loader container image (see below) |
| `ARTIFACT_DIR` | `<repo-root>/test-output` | results root |

## Nodes and parallel rungs

Each rung's pod is pinned to one node with a `nodeSelector` on the node's
`kubernetes.io/hostname` label. Every suite runs one rung per node at a time,
so with N nodes up to N rungs run side by side and a run takes roughly 1/N of
the time. A rung's collector, loaders and receiver share one pod, and its logs
go to that node's disk, so rungs on different nodes do not compete for CPU,
disk or network.

- **Horizontal and regression suites**: rungs are queued (the regression
  suite queues its fixed-rung repetitions, then the shuffled sweep) and each
  node takes the next rung when it is free, so which node runs which loader
  count is effectively random too.
- **Single-container ladder**: every node climbs its own full ladder, all
  nodes in parallel, and stops at its first rung over the loss threshold.
  Past `BENCHMARK_RATES` it keeps stepping up by `BENCHMARK_RATE_STEP` until
  it sees that loss (or reaches `BENCHMARK_MAX_RATE`), so each ceiling is a
  measured limit; `nodeCeilingBounded` records whether loss was observed. The
  artifact records each node's ceiling (`nodeCeilings`), and the suite's
  `ceiling`, which the sweeps use, is the lowest of them. A ladder that mixed
  nodes would partly measure node speed, since nodes of one instance type can
  run at different clock speeds. This takes as long as one ladder, not 1/N.
- A rung that fails stops its node (the node may be broken); the remaining
  nodes finish the queue, and the failure is reported.

Pinning does not keep other workloads off a node. Set `BENCHMARK_NODES` to
leave nodes free for other tests sharing the cluster, and keep those tests off
the benchmark's nodes: at the ceiling a rung uses most of an m7i.xlarge
worker's CPU, so a neighbour changes time-to-consume and loss. The rung's
`node` is recorded in every result.

### Cleaning up

A rung deletes its namespace when it finishes. An interrupted run can leave
namespaces behind; remove only the benchmark's with:

    oc delete ns -l test-benchmark=true

Do not use `-l test-client=true` on a shared cluster: every functional test
namespace carries that label, so it also deletes other tests' running
namespaces.

## Loader image

Each loader container runs the Go-based
[cluster-logging-load-client](https://github.com/ViaQ/cluster-logging-load-client)
(`--command generate --log-type config`), driven by a JSON payload config
(six weighted level-format message families, each ending in
`loader={{LOADER_ID}} seq={{SEQ}}`) mounted from a ConfigMap. The default image
is `quay.io/openshift-logging/cluster-logging-load-client:latest`. The image
must include both the config-payload feature (load-client PR #47:
`--payload-config`, `--loader-id`, `--start-signal-file`, `--duration`,
`--sent-count-file`) and the `--web-listen-address` flag: pod containers share
one network namespace, so the benchmark disables each loader's metrics
listener (`--web-listen-address=`) — without that flag every loader after the
first in a pod fatal-errors on the default `:8081` bind and crash-loops.
Earlier tags (`:0.3` and older) do not support these flags; pin a release tag
once one including them is cut.

Override the image with `BENCHMARK_LOAD_CLIENT_IMAGE`, for example to use a
mirror in the cluster's internal registry:

```
BENCHMARK_LOAD_CLIENT_IMAGE=image-registry.openshift-image-registry.svc:5000/openshift/cluster-logging-load-client:latest
```

## Results

The single-container suite also writes the ladder as a markdown table,
`$ARTIFACT_DIR/benchmark/singlecontainer-ladder.md` (one row per rung: node,
offered and delivered rate, loss, cores, clock, gigacycles, memory,
time-to-consume, with each node's ceiling, first lossy rung and any loader
shortfall marked), and three graphs with one line per node:
`singlecontainer-ladder-loss.png` (loss against offered rate, with the loss
threshold), `singlecontainer-ladder-throughput.png` (delivered against offered,
with the ideal line) and `singlecontainer-ladder-cpu.png` (collector cores
against offered rate). Together they show why each node backs off where it
does.

Written as JSON to `$ARTIFACT_DIR/benchmark/<suite>-results.json`
(`singlecontainer-results.json`, `horizontal-results.json`,
`regression-results.json`); the rung table is printed to the test output. The
horizontal and regression suites also write one PNG per fitted metric,
`$ARTIFACT_DIR/benchmark/<suite>-<metric>.png` (`cpuGigacycles`, `memMean`,
`timeToConsumeMs` against loader count). Plots are drawn in readable units:
CPU as cores at a fixed 3.5 GHz reference clock (gigacycles ÷ the emission
window ÷ 3.5, so the fitted line still matches the points), memory in MiB and
time-to-consume in seconds. The artifacts and the gate keep the stored units. A plot that cannot be drawn is logged
as a warning; it never fails a run.

Every rung records `timeToConsumeMs`: the wall-clock from loader release until
the receiver's unique-sequence count reaches the sent count, polled every
second and bounded by the framework's read timeout (5m). It includes the
emission window, so it measures end-to-end consumption under backlog. A rung
whose receiver never reaches the sent count (loss, or an estimated `sent`)
records `-1` (`unreached` in the table); such a rung waits out that timeout
before the usual settle check runs.

Every rung also records the collector's total CPU from loader release until
the receiver has every record:

- `cpuSeconds` is the growth of the cAdvisor `container_cpu_usage_seconds_total`
  counter from the last scrape before release to the first scrape after the
  drain. It is read from Prometheus history (PromQL `@` modifier), so a query
  that fails, for example a thanos timeout from the test host, is retried for
  up to 5m and again at the end of the suite: Prometheus keeps scraping
  regardless, and the data is still there.
- `cpuMHz` is the node's mean clock speed over the emission window, read from
  `/proc/cpuinfo` in the rung's pod every 15s.
- `cpuGigacycles` is `cpuSeconds x GHz`, the CPU work in billions of cycles.
  **This is the CPU figure the gate uses.** Nodes of one instance type can run
  at different turbo frequencies (two m7i.xlarge workers have measured 3.65
  and 3.20 GHz), and the same work then costs about 13% more CPU-seconds on
  the slower node. Gigacycles agree across such nodes.

A rung whose CPU or clock speed cannot be read records `-1` (`n/a` in the
table) and is left out of the CPU fit. The mean and peak cores sampled over
the emission window are still recorded, but they under-count whenever the
collector lags: work done after the loaders stop is never sampled, so the
window mean falls as `timeToConsumeMs` grows, even though total work is
unchanged.

Each rung waits until collector metrics are available (up to 3m after deploy)
before releasing the loaders, and samples CPU/memory over the emission window
only. Prometheus (thanos-querier) is tried on every sample; a sample that
prometheus cannot serve is taken from `oc adm top` instead, and the rung's
`source` names the backend of its last sample. A rung with no resource samples
fails.

Use the default `BENCHMARK_RUN_DURATION` of `2m`; 90s is the practical floor.
Shorter windows yield only a handful of prometheus data points (cAdvisor is
scraped every 15-30s), so CPU/memory figures become noisy.

`sent` is each loader's own emitted count. If a loader's count cannot be read,
`rate x duration` is used instead, a warning is logged, and the rung is marked
`sentEstimated` in the artifact (`(sent estimated)` in the table): treat its loss
figure as overstated.

## Regression gating

`regression/` turns the measurements into a pass/fail gate against
`test/benchmark/baseline/viaq-v1.json`, a committed artifact reviewed like code.
Each run measures:

1. **Fixed rung**: one loader at `BENCHMARK_REGRESSION_RATE`, repeated
   `BENCHMARK_REGRESSION_REPS` times on a fresh deploy each time; the medians of
   `cpuGigacycles`, `meanBytes` and `timeToConsumeMs` describe per-event cost.
2. **Horizontal sweep**: the ceiling divided across each loader count, run in a
   shuffled order, with a Theil–Sen line (median of pairwise slopes; residual
   spread measured around that line) fitted per metric (`cpuGigacycles`,
   `memMean`, `timeToConsumeMs`) against loader count. These lines describe
   per-source cost and stability.

The sweep order is shuffled because running loader counts in increasing order
ties loader count to elapsed time: anything that changes on the cluster during
the hour-long run would fit as slope. Shuffled, it shows up as scatter around
the line instead. The order and its seed are logged, recorded in the artifact
(`sweepOrderSeed`, `sweepOrder`) and replayable with `BENCHMARK_ORDER_SEED`.

### Gate mode (default)

    export KUBECONFIG=/path/to/kubeconfig
    make test-benchmark-regression

The baseline must exist; if it does not, the suite fails and names the
regenerate command. The run measures exactly what the baseline measured: its
fixed rate, ceiling, loader counts, seed and run duration. A `BENCHMARK_*`
setting that disagrees with the baseline is ignored, and the suite logs a
warning saying so. The sweep order is the exception: each gate run draws its
own shuffled order (or replays `BENCHMARK_ORDER_SEED`), since the order is not
part of what is compared. The run fails when:

- the median fixed-rung `cpuGigacycles` or `meanBytes` exceeds the baseline by more
  than `BENCHMARK_REGRESSION_TOLERANCE` (improvements never fail);
- a curve's slope exceeds the larger of
  `slope_base + |slope_base| x BENCHMARK_REGRESSION_SLOPE_TOLERANCE` (that is,
  `slope_base x (1 + tol)` for the usual positive slope) and the noise floor
  `slope_base + sigma / (x span of the baseline sweep)`;
- a curve's residual variance exceeds the larger of the baseline's times
  `BENCHMARK_REGRESSION_VAR_TOLERANCE` and the noise floor `resolution^2`;
- any rung, fixed or horizontal, loses a record (zero loss is required);
- a curve cannot be fitted, or a rung has no resource samples.

The noise floors stop near-flat or noise-free curves from failing on any
change at all. `timeToConsumeMs` is the typical case: at constant aggregate
load it is roughly flat across N and quantized to 1s polls, so its baseline
slope and residual spread are close to zero, and a purely relative limit would
collapse to zero. `sigma` is the larger of the baseline curve's `residualStd`
and the metric's resolution. The resolution is 3.5 gigacycles for `cpuGigacycles`,
1 MiB for `memMean` and 1000 ms for `timeToConsumeMs` (`CurveResolution` and
`SlopeNoiseK` in `support/regression.go`). The slope floor therefore lets the
fitted line rise by one noise unit across the swept loader range. Residual
spread within one resolution unit always passes.

Intercept shifts beyond `|intercept_base| x BENCHMARK_REGRESSION_SLOPE_TOLERANCE`
produce a warning, not a failure. A shift can come from environmental drift (a
different node, cluster load) as easily as from a code change, and the
fixed-rung check is the authority on per-event cost. The failure message lists
each metric's baseline and current value (medians, slopes, intercepts, residual
variance), headed by the baseline's commit and node for triage. The plots
overlay the baseline line (dashed) on this run's points and fitted line.

Because the gate requires zero loss at the ceiling, generate the baseline at a
ceiling with headroom. The singlecontainer ceiling can carry loss up to
`BENCHMARK_MAX_LOSS_RATIO`, so if the sweep loses records there, regenerate
with a lower `BENCHMARK_CEILING`.

### Regenerate mode

    BENCHMARK_REGENERATE_BASELINE=true make test-benchmark-regression

This mode runs the same measurements at the default loader counts
(`10,20,...,80`; `BENCHMARK_LOADERS` is ignored), makes no comparisons, and
writes `test/benchmark/baseline/viaq-v1.json` along with plots without an
overlay. The sweep ceiling is taken from `BENCHMARK_CEILING` when set,
otherwise from `$ARTIFACT_DIR/benchmark/singlecontainer-results.json` (run
`make test-benchmark` first). The value is stored in the baseline, so later
gates reuse it. A run with any loss or an unfittable curve fails **without**
writing the baseline.

Both modes also write this run's baseline-shaped result to
`$ARTIFACT_DIR/benchmark/regression-candidate-baseline.json`, which you can
inspect, or promote by copying after an intended change.

### Reviewing baseline changes

A baseline only changes through a regenerate run followed by a commit, which
makes it the human checkpoint against moving the goalposts. When reviewing the
diff of `baseline/viaq-v1.json`:

- check the provenance (`producedByCommit`, `node`, `clusterVersion`). A
  `-dirty` commit suffix means the tree had uncommitted changes;
- compare `fixedRung` medians and each curve's `slope`/`residualStd` with the
  previous values; the justification for any increase belongs in the PR;
- confirm `ceiling`, `loaderCounts`, `seed` and `runDuration` are unchanged
  unless the change is deliberate (they define what later gates measure);
- attach the regenerate run's PNGs to the PR.

| Variable | Default | Meaning |
|---|---|---|
| `BENCHMARK_REGRESSION_RATE` | `1000` | fixed-rung rate (lps); regenerate only |
| `BENCHMARK_REGRESSION_REPS` | `3` | fixed-rung repetitions, median taken |
| `BENCHMARK_REGRESSION_TOLERANCE` | `0.15` | fixed-rung cpu/mem tolerance (fraction, >= 0) |
| `BENCHMARK_REGRESSION_SLOPE_TOLERANCE` | `0.25` | curve slope tolerance (fraction, >= 0); also the intercept-warning threshold |
| `BENCHMARK_REGRESSION_VAR_TOLERANCE` | `3` | residual-variance ratio limit (>= 1) |
| `BENCHMARK_REGENERATE_BASELINE` | unset | `true` rewrites the baseline instead of gating |

`BENCHMARK_RUN_DURATION`, `BENCHMARK_SETTLE_DURATION`,
`BENCHMARK_SAMPLE_INTERVAL` and `BENCHMARK_SEED` apply as in the other suites.
In gate mode, the baseline's run duration and seed take precedence.

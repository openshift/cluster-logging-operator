# Benchmark suites

Two ginkgo suites measure the viaq v1 container pipeline on a live cluster:

- `singlecontainer/` steps a single loader up through `BENCHMARK_RATES` and records CPU, memory and loss to find the throughput ceiling.
- `horizontal/` divides that ceiling across N loaders (`BENCHMARK_LOADERS`) and asserts loss stays within `BENCHMARK_MAX_LOSS_RATIO`.

Both are skipped unless `RUN_BENCHMARK_TESTS=true`. Every spec also carries the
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

| Variable | Default | Meaning |
|---|---|---|
| `BENCHMARK_RATES` | `1000,2000,4000,8000,16000` | records/sec rungs (singlecontainer) |
| `BENCHMARK_RUN_DURATION` | `2m` | emission window per rung |
| `BENCHMARK_SETTLE_DURATION` | `15s` | receiver count must be stable this long |
| `BENCHMARK_SAMPLE_INTERVAL` | `5s` | collector metrics sampling period |
| `BENCHMARK_MAX_LOSS_RATIO` | `0.01` | tolerated loss fraction |
| `BENCHMARK_LOADERS` | `10,20,30,40,50,60,70,80` | loader counts (horizontal); scales the number of log sources at constant aggregate rate, any comma list is accepted |
| `BENCHMARK_CEILING` | unset | explicit ceiling (lps), overrides the artifact |
| `BENCHMARK_SEED` | `1` | payload corpus seed |
| `ARTIFACT_DIR` | `<repo-root>/test-output` | results root |

## Results

Written as JSON to `$ARTIFACT_DIR/benchmark/<suite>-results.json`
(`singlecontainer-results.json`, `horizontal-results.json`); the rung table is
printed to the test output.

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

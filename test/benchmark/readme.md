# Benchmark suites

Two ginkgo suites measure the viaq v1 container pipeline on a live cluster:

- `singlecontainer/` steps a single loader up through `BENCHMARK_RATES` and records CPU, memory and loss to find the throughput ceiling.
- `horizontal/` divides that ceiling across N loaders (`BENCHMARK_LOADERS`) and asserts loss stays within `BENCHMARK_MAX_LOSS_RATIO`.

Both are skipped unless `RUN_BENCHMARK_TESTS=true`.

## Running

    export KUBECONFIG=/path/to/kubeconfig
    export RELATED_IMAGE_VECTOR=quay.io/openshift-logging/vector:v0.54.0
    export IMAGE_VECTOR_RECEIVER=quay.io/openshift-logging/vector:v0.54.0-devel
    export RUN_BENCHMARK_TESTS=true
    go test ./test/benchmark/singlecontainer/ -v -timeout 2h
    go test ./test/benchmark/horizontal/ -v -timeout 2h

Run `singlecontainer` first: `horizontal` reads the ceiling from
`<repo-root>/test-output/benchmark/singlecontainer-results.json` unless
`BENCHMARK_CEILING` is set. With neither it fails naming `BENCHMARK_CEILING`.

## Tuning (environment variables)

| Variable | Default | Meaning |
|---|---|---|
| `BENCHMARK_RATES` | `1000,2000,4000,8000,16000` | records/sec rungs (singlecontainer) |
| `BENCHMARK_RUN_DURATION` | `2m` | emission window per rung |
| `BENCHMARK_SETTLE_DURATION` | `15s` | receiver count must be stable this long |
| `BENCHMARK_SAMPLE_INTERVAL` | `5s` | collector metrics sampling period |
| `BENCHMARK_MAX_LOSS_RATIO` | `0.01` | tolerated loss fraction |
| `BENCHMARK_LOADERS` | `2,4,8` | loader counts (horizontal) |
| `BENCHMARK_CEILING` | unset | explicit ceiling (lps), overrides the artifact |
| `BENCHMARK_SEED` | `1` | payload corpus seed |
| `ARTIFACT_DIR` | `<repo-root>/test-output` | results root |

## Results

Written as JSON to `$ARTIFACT_DIR/benchmark/<suite>-results.json`
(`singlecontainer-results.json`, `horizontal-results.json`); the rung table is
printed to the test output.

Resource figures can be zero when the run window is shorter than the metrics scrape interval; the suites now fail such rungs. Use a `BENCHMARK_RUN_DURATION` of at least ~45s.

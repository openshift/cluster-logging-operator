# OpenTelemetry Collector Input Package

This package contains input-specific configurations for OpenTelemetry Collector receivers, using the operator types defined in `internal/generator/impl/otelc/api/receivers/operators`.

## Purpose

The `input` package provides high-level, opinionated receiver pipelines for common log input sources. These functions create complete operator chains that:
1. Parse input-specific log formats
2. Extract metadata
3. Map to the standardized data model attributes, plus the deprecated ViaQ
   names for consumer compatibility
4. Transform data for compatibility with observability backends

## Structure

- `factory.go` - Entry point: `input.New(input, resNames, secrets, op)` maps an adapted forwarder input to its receivers (currently container sources only)

### Container Logs (`container/` subpackage)

Functions for parsing CRI-O container logs from Kubernetes pods, mapping them to the attributes defined in the [Red Hat Observability Data Model](https://github.com/rhobs/observability-data-model/blob/main/cluster-logging.md).

**Available Functions:**

- **`container.New(spec obs.InputSpec)`** - Creates a `FileLog` receiver for a container input source, wired with the CRI-O operator pipeline

- **`container.NewOperators(clusterUID, nodeName, logSource, logType string)`** - The operator pipeline applied after the container parser
  - The `container` parser (type: container, format: crio) parses the CRI-O
    log format `<timestamp> <stream> <tags> <log>`, recombines partial (P/F)
    lines and derives the `k8s.*` resource attributes from the log file path
  - Copies the kubernetes identity to the deprecated ViaQ names
  - Adds `k8s.node.name` and the OpenShift attributes, resolving the cluster
    UID and node name from the collector environment (the env vars set on
    the OpenTelemetryCollector CR):
    - `openshift.cluster.uid`
    - `openshift.log.source`
    - `openshift.log.type`

## Attribute Mapping

### Non-Deprecated Attributes

The operator pipelines map CRI-O container logs to these **non-deprecated** attributes:

#### Resource Attributes (same for all records in a stream)
- `k8s.namespace.name` ← extracted from file path
- `k8s.pod.name` ← extracted from file path
- `k8s.pod.uid` ← extracted from file path
- `k8s.container.name` ← extracted from file path
- `k8s.container.restart_count` ← extracted from file path
- `k8s.node.name` ← provided via parameter (optional)
- `openshift.cluster.uid` ← provided via parameter (optional)
- `openshift.log.source` ← provided via parameter (optional)
- `openshift.log.type` ← provided via parameter (optional)

#### Log Attributes (can vary per record)
- `log.iostream` ← parsed from CRI-O stream field (stdout/stderr)

### Deprecated Attributes (compatibility)

The deprecated ViaQ attributes are emitted alongside their data model
counterparts because consumers (including the lokistack queries) still rely
on these names; they will be dropped deliberately:
- `kubernetes.namespace_name` ← mirrors `k8s.namespace.name`
- `kubernetes.pod_name` ← mirrors `k8s.pod.name`
- `kubernetes.container_name` ← mirrors `k8s.container.name`
- `openshift.cluster_id` ← mirrors `openshift.cluster.uid`
- `log_type` ← mirrors `openshift.log.type`
- `log_source` ← mirrors `openshift.log.source`

Not emitted:
- `kubernetes.host` (use `k8s.node.name`)

## Usage Example

```go
package main

import (
    "github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/receivers"
    "github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/input/container"
    "gopkg.in/yaml.v3"
)

func main() {
    // Create FileLog receiver (name, include patterns...)
    fileLog := receivers.NewFileLog("", "/var/log/pods/*/*/*.log")
    fileLog.StartAt = "end"
    fileLog.IncludeFilePath = true

    // Add the CRI-O operator pipeline
    fileLog.Operators = container.NewOperators(
        "my-cluster-uuid",
        "my-node-name",
        "container",
        "application",
    )

    // Marshal to YAML
    data, _ := yaml.Marshal(fileLog)
    println(string(data))
}
```

### Output

```yaml
include:
  - /var/log/pods/*/*/*.log
start_at: end
include_file_path: true
operators:
  - type: container
    id: parse_container
    output: remove_logtag
    format: crio
    add_metadata_from_filepath: true
  # ... (full pipeline as defined in container/operators.go)
```

## Testing

Run the test suite:

```bash
go test -v github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/input/...
```

## References

- [Red Hat Observability Data Model - Cluster Logging](https://github.com/rhobs/observability-data-model/blob/main/cluster-logging.md)
- [OpenTelemetry Collector FileLog Receiver](https://github.com/open-telemetry/opentelemetry-collector-contrib/tree/main/receiver/filelogreceiver)
- [CRI-O Log Format](https://github.com/cri-o/cri-o/blob/main/docs/crio.8.md#logging)

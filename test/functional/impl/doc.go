// Package impl selects the collector implementation the functional tests
// run against, chosen at compile time by a build tag: -tags otel selects
// the otelc implementation; without the tag (the default, like the
// collector the product deploys) the vector implementation is selected.
package impl

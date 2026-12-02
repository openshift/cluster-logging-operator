// Package impl selects the collector implementation the functional tests
// run against, chosen at compile time by a build tag: -tags vector or
// -tags otel. The LogCollectionType constant is undefined without a tag,
// forcing an explicit choice.
package impl

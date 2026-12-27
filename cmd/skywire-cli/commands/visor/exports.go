// Package clivisor cmd/skywire-cli/commands/visor/exports.go c4-vis-cli
//
// Exposes visor handlers so the top-level shortcuts reuse Run without sharing the
// *cobra.Command, which can carry only one GroupID.
package clivisor

// PKCmd is the `cli visor pk` command. Top-level `cli pk` reuses its Run.
var PKCmd = pkCmd

// PKDNSLabelCmd is the `cli visor pk dnslabel` subcommand. Top-level
// `cli pk dnslabel` re-mounts the same Command so both paths reach it.
var PKDNSLabelCmd = pkDNSLabelCmd

// SummaryCmd is the `cli visor info` command. Top-level `cli status`
// reuses its Run; the leaf name differs only at the root.
var SummaryCmd = summaryCmd

// HaltCmd is the `cli visor halt` command. Top-level `cli halt`
// reuses its Run.
var HaltCmd = shutdownCmd

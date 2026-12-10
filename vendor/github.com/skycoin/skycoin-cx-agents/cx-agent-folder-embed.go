// Package cxagents carries the cx-agent source folder, so a program that runs
// cx-agent away from this repository, such as deskrunner, has it built in.
package cxagents

import "embed"

// CxAgentFolder holds the t0-cx-agent-cx folder.
//
//go:embed all:t0-cx-agent-cx
var CxAgentFolder embed.FS

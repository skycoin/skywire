# AGENTS.md

Guidance for AI coding agents working in this repository.

These rules are combined from the agent and AI policies of the upstream
projects this one contributes to and depends on.

- tinygo-org/tinygo and tinygo-org/net, `AGENTS.md`
- mvdan/sh, `AGENTS.md`
- u-root/u-root, `AI_POLICY.md`, itself adapted from Delve and Ghostty

## There are humans here

Every issue, pull request and review comment is read by a person who is
donating the time to read it. Work that has not been checked moves the cost of
checking it onto them.

## Communication style

Use simple direct language everywhere outside the code. That includes commit
messages, pull request titles and descriptions, issues, and review comments.

Lead with the change and the reason for it. Two or three short paragraphs is
usually the whole description. Include a measurement, a table or a log excerpt
only where it is the evidence for a claim, not one for every claim.

Avoid extra colons, semicolons and dashes. Write plain sentences instead. AI
writing is verbose by default and adds noise that hides the point, so trim it
before it leaves the machine.

## Comments

Omit redundant comments. Where a comment is needed, keep it to two lines.
Say why, not what. A longer reason belongs in the commit message.

Where a comment records a specific requirement, cite the source, including the
section number, page number or URL.

## Naming

Every name says what it is. A reader should know what a function does or what
a type holds from its name alone, without opening the definition. A name that
does not describe itself is a defect, and review treats it as one.

Build names from the general to the specific, so related names share a prefix
and sort next to each other. Prefer `RouteGroupClose` and `RouteGroupOpen`
over `CloseGroup` and `OpenRouteGroup`. The package name is part of every call
site, so do not repeat it. Write `rewards.ServerRun`, not
`rewards.RewardsServerRun`.

These names do not describe anything and are not used for new code: `Data`,
`Info`, `Tmp`, `Temp`, `Item`, `Thing`, `Stuff`, `Misc`, `Do`, `Handle`,
`Handler`, `Process`, `Manager`, `Helper` and `Util`, alone or as the whole
meaning of a longer name. The same applies to packages. Name a package after
its subject, never `util`, `common`, `helpers` or `misc`. A bare `Get` is
only acceptable on a type whose name already says what it returns.

Booleans take no `is` or `has` prefix. Write `connected`, not `isConnected`.

Abbreviations are allowed only where they are the usual name, such as `ID`,
`PK`, `RPC`, `TCP` or `JSON`.

Go keeps a few conventions that these rules do not override. Error types keep
the `Error`, `Unwrap`, `Is` and `As` methods that the standard library calls.
Receivers and loop indexes keep their short names.

Renaming an exported identifier is a change of its own. Open an issue with a
table of the old and new names, do the rename in its own pull request after
other work on the same files has merged, and add a CHANGELOG line. Never
rename anything that leaves the process: REST paths, JSON fields, RPC method
names, CLI commands, flags and config keys are used by other programs and by
nodes that are already deployed.

## No coding tool attributions

Never add `Co-Authored-By`, a "Generated with" footer, or any other coding tool
attribution to a commit, pull request, issue or comment.

Some projects require AI assistance to be disclosed. They ask for free-form
prose in the pull request body, which is what to write. Still never a trailer.

## Verify before you submit

Run the change. Do not submit code that is only plausibly correct.

Never write code for a platform or environment you cannot test on. Where
something was not verified, say so plainly rather than implying it was.

Where a real implementation is the oracle, check against it rather than against
your own reasoning. For this repository that means a live visor, and for a
network change a second visor to talk to.

A speed claim about a hot loop needs more than one build to back it. Where the
linker places a loop can move a benchmark by 30 to 40 percent with no change
to the code (skycoin-cx #470). Compare medians over several builds, or count
the operations, before calling a change faster or slower.

## Commits

The subject line is `package: lowercase summary` with no trailing period. Use a
comma separated list for several packages, and `all:` for a repo wide change.

Any behavior change gets a body, wrapped at about 72 columns, giving the
symptom, the cause and the fix. `Fixes #N` closes an issue and `For #N`
references one without closing it.

Organize a change into small commits that each build and pass the tests. A
commit whose only purpose is to fix up an earlier one in the same branch does
not belong in the final history.

## Pull requests

Avoid force pushing while a review is in progress, because it breaks the
conversation. Push fixup commits instead, then rebase once and force push a
single time when the review is done.

Load an issue's comments before acting on it, not just its description.

Branch from `develop`. Never push to `develop` directly.

Release notes group merged pull requests by the prefix list in the title (see
`scripts/releasenotes`). A change that makes operators do something on upgrade
gets the label `release-note: action` or a line `Operators: <what to do>` in
the pull request body, and it is listed under Needs action at the top.

## Working in this repository

`go build .` at the repository root builds the single binary that holds every
subcommand. Do not use `go build ./...`, which builds the same code many times
over.

`make check` runs the linters, `go vet`, the config generation and help smoke
checks, and the tests. It serializes itself with a lock file, so two concurrent
runs will not fight over the machine.

`make check-names` enforces the Naming section. Existing names are listed in
`scripts/guard/names-allowlist.txt`, which only shrinks.

`make check-ifaces` fails when an interface embeds another interface. List the
methods instead. `scripts/guard/iface-allowlist.txt` only shrinks.

`make check-inits` fails on a `func init()` outside package main. Call an
explicit setup function from main instead. `scripts/guard/init-allowlist.txt`
only shrinks.

`make check-comments` fails when a file gets more comment lines over the two line
limit than `scripts/guard/comments-allowlist.txt` gives it. After shortening
comments, run `go run ./scripts/guard -update comments` to lower the counts.

`make check-layers` fails when a package imports one with a higher `c<layer>` label or
two systems of one layer import each other, see docs/code-descriptors.md.
`go run ./scripts/guard -list layers` prints the tiers.

`make format` fixes import order and formatting. `make lint` needs
`make install-linters` first.

`make build-wasm` compile checks the js/wasm module.

Do not add a `replace` directive to `go.mod`. Import a fork by its own module
path instead.

Prefer `skywire cli visor state` and the other CLI queries over grepping a log
file. The CLI is the supported way to read a running visor.

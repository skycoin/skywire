# version

A small binary that prints the build info of skywire. `skywire --version` and
`skywire cli version` give the same version.

The version comes from the tag and commit that the Go toolchain stores in the
binary. `go build` does that by itself in a git checkout.

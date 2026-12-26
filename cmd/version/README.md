# version

A small binary that prints the build info of skywire.
`skywire cli version --local` prints it too.

The version comes from the tag and commit that the Go toolchain stores in the
binary. `go build` does that by itself in a git checkout.

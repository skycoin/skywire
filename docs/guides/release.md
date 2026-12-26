# How to make a release

GitHub Actions builds and publishes a release when a version tag is pushed.
There is nothing to build on your own machine.

1. Write the entry for the new version at the top of `CHANGELOG.md`. List the
   merged pull requests with:

   ```
   ./scripts/changelog.sh <lowest-pr-number> <highest-pr-number>
   ```

   A change that operators must act on gets a line that starts with
   `Operators:`.

2. Merge that change to `develop` with a pull request, and wait for its checks.

3. Tag the merged commit and push the tag:

   ```
   git tag -a vX.Y.Z -m "vX.Y.Z" <commit>
   git push <remote> vX.Y.Z
   ```

   `<remote>` is your git remote for `skycoin/skywire`. A tag with a dash, such
   as `vX.Y.Z-alpha1`, makes a prerelease.

4. Wait for the `release` workflow. Then check that all packages are on the
   [releases page](https://github.com/skycoin/skywire/releases).

5. Sign the checksums with the offline key. See
   [release-signing.md](../packaging/release-signing.md#sign-a-tagged-release-offline).

## What the workflows do

`.github/workflows/release.yml` creates the GitHub release and builds the
Linux, macOS and Windows packages, the wasm module, the Android app and the
docker image. When all of them are there it uploads `checksums.txt` and its signature
`checksums.txt.sig`.

The release notes come from `scripts/releasenotes`. They group the merged pull
requests by the prefix in the title. A pull request with the label
`release-note: action`, or with an `Operators:` line in its description, is
listed at the top under "Needs action".

`.github/workflows/release-tinygo.yml` adds experimental Linux builds with
`-tinygo` in the name. The release does not wait for it.

## Build the files again

If a job fails for a reason outside the code, run it again from the Actions
page. Both workflows can also be started by hand with the name of an existing
tag. They build that tag again and replace its files. The tag itself does not
move. A fix in the code needs a new version.

If `checksums.txt` changed after you signed it, sign it again.

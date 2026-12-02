# build_cores

make build and make release-archives write build_cores.tar.zst here, the
cx build cores of one platform as one zstd tar stream, and build cx with the
cxcoresembedded tag, which embeds this directory (decision D233). The archive
is gitignored and never committed. This file keeps the embed pattern
matching in a checkout or a module without the archive, so go mod vendor in a
module that imports cx finds the files of every build tag.

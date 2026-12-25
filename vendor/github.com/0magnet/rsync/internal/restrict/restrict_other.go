//go:build !linux || !landlock

package restrict

// TODO: implement support for OpenBSD unveil(2)?

func MaybeFileSystem(_, _ []string) error { return nil }

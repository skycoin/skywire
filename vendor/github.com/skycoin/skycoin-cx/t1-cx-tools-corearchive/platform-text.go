package corearchive

// PlatformText is the GOOS and GOARCH of the cores of an archive, as
// goos/goarch.
type PlatformText string

// PlatformTextOf returns the platform text of goos and goarch, goos/goarch.
func PlatformTextOf(goos PlatformOperatingSystemName, goarch PlatformArchitectureName) PlatformText {
	return PlatformText(goos) + "/" + PlatformText(goarch)
}

// Package launcher pkg/app/launcher/binary_name_test.go c2-vis-appsvc
package launcher

import "testing"

// Every name here must stay inside bin_path when joined at launch
// (filepath.Join(lc.BinPath, name)).
func TestValidBinaryName(t *testing.T) {
	for _, name := range []string{"skywire-go", "skywire.exe", "apps/foo.v1.0"} {
		if !ValidBinaryName(name) {
			t.Errorf("ValidBinaryName(%q) = false, want true", name)
		}
	}
	for _, name := range []string{
		"",
		"../sh",
		"../../system/bin/sh",
		"a/../../sh",
		"..",
		"/bin/sh",
		"/absolute/dir/binary",
	} {
		if ValidBinaryName(name) {
			t.Errorf("ValidBinaryName(%q) = true, want false", name)
		}
	}
}

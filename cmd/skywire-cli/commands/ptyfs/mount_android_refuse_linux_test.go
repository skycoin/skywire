//go:build linux && !android

package cliptyfs

import "testing"

func TestMountAndroidRefuse(t *testing.T) {
	if err := mountAndroidRefuse(false); err != nil {
		t.Errorf("not sandboxed: %v", err)
	}
	if err := mountAndroidRefuse(true); err == nil {
		t.Error("sandboxed: want an error")
	}
}

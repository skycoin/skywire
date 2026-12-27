package idxdb

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewDriveIdxDB(t *testing.T) {

	t.Run("garbage file is repaired and recreated", func(t *testing.T) {
		// A garbage file is moved aside and replaced by an empty IdxDB, which is fine because
		// the index is a cache rebuilt from peers.
		defer os.Remove(testFileName) //nolint:errcheck,gosec
		defer cleanupCorruptSiblings(testFileName)

		fl, err := os.Create(testFileName)
		if err != nil {
			t.Error(err)
			return
		}
		if _, err := fl.Write([]byte("Abra-Cadabra")); err != nil {
			fl.Close() //nolint:errcheck,gosec
			t.Error(err)
			return
		}
		if err := fl.Close(); err != nil {
			t.Error(err)
			return
		}

		idx, err := NewDriveIdxDB(testFileName)
		if err != nil {
			t.Fatalf("expected auto-repair to recover, got error: %v", err)
		}
		idx.Close() //nolint:errcheck,gosec

		// A .corrupt.<ts> sibling proves that repair ran and bbolt did not accept the garbage.
		entries, err := os.ReadDir(filepath.Dir(absDir(testFileName)))
		if err != nil {
			t.Fatalf("ReadDir: %v", err)
		}
		var foundBak bool
		base := filepath.Base(testFileName) + ".corrupt."
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), base) {
				foundBak = true
				break
			}
		}
		if !foundBak {
			t.Errorf("expected %s.corrupt.* sibling after auto-repair", filepath.Base(testFileName))
		}
	})

	// It's impossible to test

	// t.Run("cant create bucket", func(t *testing.T) {
	// })

}

func absDir(name string) string {
	if filepath.IsAbs(name) {
		return name
	}
	cwd, err := os.Getwd()
	if err != nil {
		return name
	}
	return filepath.Join(cwd, name)
}

func cleanupCorruptSiblings(testFile string) {
	base := filepath.Base(testFile) + ".corrupt."
	dir := filepath.Dir(absDir(testFile))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), base) {
			os.Remove(filepath.Join(dir, e.Name())) //nolint:errcheck,gosec
		}
	}
}

func Test_incSlice(t *testing.T) {
	x := []byte{0, 0xff}
	incSlice(x)
	if x[0] != 0x01 || x[1] != 0x00 {
		t.Error("wrong")
	}
}

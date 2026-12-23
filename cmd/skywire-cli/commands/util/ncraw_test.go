package cliutil

import (
	"bytes"
	"io"
	"testing"
)

// TestNCRawKeysCopy sends every key but Ctrl-], which ends the copy.
func TestNCRawKeysCopy(t *testing.T) {
	keys := io.MultiReader(bytes.NewReader([]byte("a\x1b[D\x03")), bytes.NewReader([]byte("b\x1dc")))
	var sent bytes.Buffer
	if err := ncRawKeysCopy(&sent, keys); err != nil {
		t.Fatal(err)
	}
	if sent.String() != "a\x1b[D\x03b" {
		t.Errorf("sent %q", sent.String())
	}
}

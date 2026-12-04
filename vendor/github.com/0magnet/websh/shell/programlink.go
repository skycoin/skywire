package shell

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
)

// programLinkMagic starts a program link: a small text file on the PATH that
// names an installed program instead of holding it. The program's bytes are
// kept by bottle's program store, beside the filesystem rather than in it,
// so a filesystem snapshot carries only the link.
const programLinkMagic = "#!wasm-url "

// programLink is an installed program: where it came from, the sha256 of the
// bytes as fetched (its key in the program store), their size, the size of
// the module they hold, and whether they are gzip.
type programLink struct {
	URL    string
	SHA256 string
	Size   int64
	Wasm   int64
	Gzip   bool
}

// programLinkStoreKey is the link's key in the program store.
func (l programLink) programLinkStoreKey() string { return "sha256:" + l.SHA256 }

// String is the link as written to its file.
func (l programLink) String() string {
	return fmt.Sprintf("%s%s sha256=%s size=%d wasm=%d gzip=%t\n", programLinkMagic, l.URL, l.SHA256, l.Size, l.Wasm, l.Gzip)
}

// programLinkParse reads a link from the start of a file, reporting false
// when the file is not one.
func programLinkParse(head []byte) (programLink, bool) {
	if !bytes.HasPrefix(head, []byte(programLinkMagic)) {
		return programLink{}, false
	}
	line, err := bufio.NewReader(bytes.NewReader(head)).ReadString('\n')
	if err != nil && line == "" {
		return programLink{}, false
	}
	fields := strings.Fields(strings.TrimPrefix(line, programLinkMagic))
	if len(fields) == 0 {
		return programLink{}, false
	}
	l := programLink{URL: fields[0]}
	for _, f := range fields[1:] {
		k, v, ok := strings.Cut(f, "=")
		if !ok {
			continue
		}
		switch k {
		case "sha256":
			l.SHA256 = v
		case "size":
			l.Size, _ = strconv.ParseInt(v, 10, 64) //nolint:errcheck // a bad size reads as unknown
		case "wasm":
			l.Wasm, _ = strconv.ParseInt(v, 10, 64) //nolint:errcheck // a bad size reads as unknown
		case "gzip":
			l.Gzip = v == "true"
		}
	}
	if b, err := hex.DecodeString(l.SHA256); err != nil || len(b) != 32 {
		return programLink{}, false
	}
	return l, true
}

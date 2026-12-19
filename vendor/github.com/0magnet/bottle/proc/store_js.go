//go:build js && wasm

package proc

import (
	"errors"
	"io"
	"syscall/js"
)

// storeChunk is how much of a program is copied into the page at a time.
const storeChunk = 1 << 20

// StorePut keeps the program read from r under key in the page's program
// store, Cache Storage beside the filesystem, and returns the number of
// bytes kept. gz says r is gzip, which is inflated when the program is
// compiled. Run it with Cmd.Store.
func StorePut(key string, r io.Reader, gz bool) (int64, error) {
	proc, err := procJS()
	if err != nil {
		return 0, err
	}
	parts := js.Global().Get("Array").New()
	buf := make([]byte, storeChunk)
	var n int64
	for {
		m, err := r.Read(buf)
		if m > 0 {
			u := js.Global().Get("Uint8Array").New(m)
			js.CopyBytesToJS(u, buf[:m])
			parts.Call("push", u)
			n += int64(m)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return n, err
		}
	}
	if _, err := await(proc.Call("storePut", key, parts, gz)); err != nil {
		return n, err
	}
	return n, nil
}

// StoreHas reports whether the program store holds key.
func StoreHas(key string) (bool, error) {
	proc, err := procJS()
	if err != nil {
		return false, err
	}
	v, err := await(proc.Call("storeHas", key))
	if err != nil {
		return false, err
	}
	return v.Truthy(), nil
}

// StoreRemove drops key from the program store.
func StoreRemove(key string) error {
	proc, err := procJS()
	if err != nil {
		return err
	}
	_, err = await(proc.Call("storeRemove", key))
	return err
}

// procJS is the page's proc.js, or an error when it has none or one from
// before the program store.
func procJS() (js.Value, error) {
	proc := js.Global().Get("proc")
	if !proc.Truthy() || proc.Get("storePut").Type() != js.TypeFunction {
		return js.Value{}, errors.New("proc: no program store on this page")
	}
	return proc, nil
}

// StoreRename moves a stored program from one key to another, as an
// installer does once it knows the hash of what it stored.
func StoreRename(from, to string) error {
	proc, err := procJS()
	if err != nil {
		return err
	}
	v, err := await(proc.Call("storeRename", from, to))
	if err != nil {
		return err
	}
	if !v.Truthy() {
		return errors.New("proc: no stored program " + from)
	}
	return nil
}

// StoreEntry is a program named in the store's index: its key, where it came
// from, the size of the bytes stored (gzip or not) and of the module, and
// when it was named, in Unix milliseconds.
type StoreEntry struct {
	Key     string `json:"key"`
	URL     string `json:"url"`
	Size    int64  `json:"size"`
	Wasm    int64  `json:"wasm"`
	MtimeMs int64  `json:"mtimeMs,omitempty"`
}

// StoreIndexSet names e as name in the store's index, which a store mount
// (StoreMount) shows as files. A nil e forgets name.
func StoreIndexSet(name string, e *StoreEntry) error {
	proc, err := procJS()
	if err != nil {
		return err
	}
	v := js.Null()
	if e != nil {
		v = js.ValueOf(map[string]any{"key": e.Key, "url": e.URL, "size": e.Size, "wasm": e.Wasm})
	}
	_, err = await(proc.Call("storeIndexSet", name, v))
	return err
}

// StoreMount shows the store at prefix as a read-only directory: a file per
// indexed program whose bytes are stored, reading as its module.
func StoreMount(prefix string) error {
	proc, err := procJS()
	if err != nil {
		return err
	}
	_, err = await(proc.Call("storeMount", prefix))
	return err
}

// StoreKeyOf returns the store key of the program at path when path is a
// file under a store mount, so a caller can run it with Cmd.Store instead of
// reading it.
func StoreKeyOf(path string) (string, bool) {
	proc, err := procJS()
	if err != nil {
		return "", false
	}
	v := proc.Call("storeKeyOf", path)
	if v.Type() != js.TypeString {
		return "", false
	}
	return v.String(), true
}

// StoreTreeEntry is one member of a package tree kept in the store as an
// uncompressed tar: its path in the tree, its type ("f", "d" or "l"), mode,
// size, the offset of its bytes in the tar, a link's target, and whether it
// is a wasm program, which spawn then runs by its path.
type StoreTreeEntry struct {
	Path    string `json:"p"`
	Type    string `json:"t"`
	Mode    uint32 `json:"m"`
	Size    int64  `json:"s,omitempty"`
	Offset  int64  `json:"o,omitempty"`
	Target  string `json:"l,omitempty"`
	Program bool   `json:"x,omitempty"`
	MtimeMs int64  `json:"mt,omitempty"`
}

// StoreTreeMount shows the tar stored under key as a read-only directory at
// prefix, its members described by entriesJSON, a JSON array of
// StoreTreeEntry. Reads slice the stored bytes, nothing is copied into the
// filesystem, and each program member runs by its path.
func StoreTreeMount(prefix, key, entriesJSON string) error {
	proc, err := procJS()
	if err != nil {
		return err
	}
	if proc.Get("storeTreeMount").Type() != js.TypeFunction {
		return errors.New("proc: this page's proc.js cannot mount a package tree")
	}
	return jsCall(func() { proc.Call("storeTreeMount", prefix, key, entriesJSON) })
}

// StoreTreeUnmount takes away a tree StoreTreeMount showed at prefix.
func StoreTreeUnmount(prefix string) error {
	proc, err := procJS()
	if err != nil {
		return err
	}
	if proc.Get("storeTreeUnmount").Type() != js.TypeFunction {
		return nil
	}
	return jsCall(func() { proc.Call("storeTreeUnmount", prefix) })
}

// jsCall runs f, returning a JS exception it throws as an error.
func jsCall(f func()) (err error) {
	defer func() {
		if r := recover(); r != nil {
			if je, ok := r.(js.Error); ok {
				err = je
				return
			}
			panic(r)
		}
	}()
	f()
	return nil
}

// StorePersist asks the browser to keep the store through storage pressure
// and reports whether it will. Without it the browser may clear the store,
// and a program then has to be fetched again.
func StorePersist() (bool, error) {
	proc, err := procJS()
	if err != nil {
		return false, err
	}
	v, err := await(proc.Call("storePersist"))
	if err != nil {
		return false, err
	}
	return v.Truthy(), nil
}

// StoreOpen reads key's bytes as they were stored, gzip and all, which is
// what their sha256 was taken over.
func StoreOpen(key string) (io.ReadCloser, error) {
	proc, err := procJS()
	if err != nil {
		return nil, err
	}
	r, err := await(proc.Call("storeRaw", key))
	if err != nil {
		return nil, err
	}
	if !r.Truthy() || !r.Get("body").Truthy() {
		return nil, errors.New("proc: no stored program " + key)
	}
	return &storeReader{rd: r.Get("body").Call("getReader")}, nil
}

// storeReader reads a JS ReadableStream of bytes.
type storeReader struct {
	rd   js.Value
	rest []byte
	done bool
}

func (s *storeReader) Read(p []byte) (int, error) {
	for len(s.rest) == 0 {
		if s.done {
			return 0, io.EOF
		}
		v, err := await(s.rd.Call("read"))
		if err != nil {
			return 0, err
		}
		if v.Get("done").Truthy() {
			s.done = true
			continue
		}
		chunk := v.Get("value")
		s.rest = make([]byte, chunk.Length())
		js.CopyBytesToGo(s.rest, chunk)
	}
	n := copy(p, s.rest)
	s.rest = s.rest[n:]
	return n, nil
}

func (s *storeReader) Close() error {
	if !s.done {
		s.rd.Call("cancel")
		s.done = true
	}
	return nil
}

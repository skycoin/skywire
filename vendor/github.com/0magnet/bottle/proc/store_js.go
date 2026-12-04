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

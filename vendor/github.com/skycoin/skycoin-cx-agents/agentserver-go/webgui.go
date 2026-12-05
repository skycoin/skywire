package agentserver

import (
	"bytes"
	"compress/gzip"
	"embed"
	"io"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"sync"
)

// webguiFiles are the web GUI: index.html, style.css, loader.js,
// wasm_exec.js and agent-server.wasm.gz, which make webgui builds.
//
//go:embed webgui
var webguiFiles embed.FS

// webguiServe serves the GUI at /, same origin as the API (question 2).
// With -webgui DIR it serves DIR instead, for GUI work and tests.
func (s *server) webguiServe() http.Handler {
	var files fs.FS
	if s.options.webguiDir != "" {
		files = os.DirFS(s.options.webguiDir)
	} else {
		files, _ = fs.Sub(webguiFiles, "webgui")
	}
	fileServer := http.FileServerFS(files)
	wasmCache := &webguiWasmCache{files: files, read: map[string]webguiWasmFile{}}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Referrer-Policy", "no-referrer")
		header.Set("Cache-Control", "no-cache")
		if strings.HasSuffix(r.URL.Path, ".wasm") {
			header.Set("Content-Type", "application/wasm")
			header.Add("Vary", "Accept-Encoding")
			packed, plain := wasmCache.wasmRead(strings.TrimPrefix(r.URL.Path, "/"))
			if packed != nil && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
				header.Set("Content-Encoding", "gzip")
				w.Write(packed)
				return
			}
			if plain != nil {
				w.Write(plain)
				return
			}
			if packed != nil {
				reader, err := gzip.NewReader(bytes.NewReader(packed))
				if err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				io.Copy(w, reader)
				return
			}
		}
		fileServer.ServeHTTP(w, r)
	})
}

// webguiWasmFile is a wasm file of the GUI, gzip compressed and plain.
type webguiWasmFile struct {
	packed []byte
	plain  []byte
}

// webguiWasmCache holds the wasm files of one GUI folder once read.
type webguiWasmCache struct {
	files fs.FS
	mu    sync.Mutex
	read  map[string]webguiWasmFile
}

// wasmRead is fileName compressed with gzip, and plain when the folder
// holds it plain, read once. The built in GUI holds only fileName.gz, which
// webguiServe decompresses for a client that does not take gzip. A -webgui
// folder may hold the plain file only, which is compressed here.
func (cache *webguiWasmCache) wasmRead(fileName string) (packed, plain []byte) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if found, cached := cache.read[fileName]; cached {
		return found.packed, found.plain
	}
	var found webguiWasmFile
	if content, err := fs.ReadFile(cache.files, fileName+".gz"); err == nil {
		found.packed = content
	} else if content, err := fs.ReadFile(cache.files, fileName); err == nil {
		found.plain = content
		var out bytes.Buffer
		writer, _ := gzip.NewWriterLevel(&out, gzip.BestCompression)
		writer.Write(content)
		writer.Close()
		found.packed = out.Bytes()
	}
	cache.read[fileName] = found
	return found.packed, found.plain
}

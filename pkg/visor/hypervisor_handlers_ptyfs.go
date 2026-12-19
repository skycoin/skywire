// Package visor pkg/visor/hypervisor_handlers_ptyfs.go c3-vis-core
//
// pty fs mounts for the Android app. The mounts routes edit pty_fs_mounts
// on any visor, as `skywire cli pty fs mounts` does. The document routes
// serve this process's mounts from Options.PtyFsDocuments, so the app's
// DocumentsProvider can show them in the Files app.
package visor

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"strconv"
	"sync"

	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/ptyfsdocuments"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

const (
	// ptyFsReadMax bounds one read or write request.
	ptyFsReadMax = 4 << 20
	// ptyFsOpenFilesMax bounds the files a client keeps open at once.
	ptyFsOpenFilesMax = 256
)

// ptyFsRoutes registers the pty fs routes.
func (hv *Hypervisor) ptyFsRoutes(r *httputil.Router) {
	r.Get("/visors/{pk}/pty-fs/mounts", hv.getPtyFsMounts())
	r.Post("/visors/{pk}/pty-fs/mounts", hv.postPtyFsMount())
	r.Delete("/visors/{pk}/pty-fs/mounts", hv.deletePtyFsMount())

	r.Get("/pty-fs/status", hv.getPtyFsStatus())
	r.Get("/pty-fs/roots", hv.getPtyFsRoots())
	r.Get("/pty-fs/document", hv.getPtyFsDocument())
	r.Get("/pty-fs/children", hv.getPtyFsChildren())
	r.Get("/pty-fs/child", hv.getPtyFsChild())
	r.Post("/pty-fs/create", hv.postPtyFsCreate())
	r.Post("/pty-fs/delete", hv.postPtyFsDelete())
	r.Post("/pty-fs/rename", hv.postPtyFsRename())
	r.Post("/pty-fs/files", hv.postPtyFsFileOpen())
	r.Get("/pty-fs/files/{file}", hv.getPtyFsFileRead())
	r.Put("/pty-fs/files/{file}", hv.putPtyFsFileWrite())
	r.Get("/pty-fs/files/{file}/size", hv.getPtyFsFileSize())
	r.Post("/pty-fs/files/{file}/sync", hv.postPtyFsFileSync())
	r.Delete("/pty-fs/files/{file}", hv.deletePtyFsFile())
}

// ptyFsMountState is a saved mount and, on this visor, whether its root is
// served now.
type ptyFsMountState struct {
	visorconfig.PtyFsMount
	RootID string `json:"root_id"`
	Served bool   `json:"served"`
}

// ptyFsStatus tells the app whether mounts show as documents here, and what
// the peer must run so this visor may mount it.
type ptyFsStatus struct {
	Documents        bool   `json:"documents"`
	WhitelistCommand string `json:"whitelist_command"`
}

type ptyFsRoot struct {
	ID         string `json:"id"`
	DocumentID string `json:"document_id"`
	Title      string `json:"title"`
	Summary    string `json:"summary"`
	Writable   bool   `json:"writable"`
}

type ptyFsRoots struct {
	Generation uint64      `json:"generation"`
	Roots      []ptyFsRoot `json:"roots"`
}

type ptyFsDocument struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Dir      bool   `json:"dir"`
	Size     int64  `json:"size"`
	ModTime  int64  `json:"mod_time_ms"`
	Writable bool   `json:"writable"`
}

type ptyFsCreateRequest struct {
	ParentID string `json:"parent_id"`
	Name     string `json:"name"`
	Dir      bool   `json:"dir"`
}

type ptyFsRenameRequest struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type ptyFsDeleteRequest struct {
	ID string `json:"id"`
}

type ptyFsOpenRequest struct {
	ID string `json:"id"`
	// Mode is an Android open mode: r, w, wt, wa, rw or rwt.
	Mode string `json:"mode"`
}

type ptyFsOpenReply struct {
	File     uint64 `json:"file"`
	Size     int64  `json:"size"`
	Writable bool   `json:"writable"`
}

type ptyFsDocumentIDReply struct {
	ID string `json:"id"`
}

type ptyFsSizeReply struct {
	Size int64 `json:"size"`
}

type ptyFsWriteReply struct {
	Written int `json:"written"`
}

// ptyFsOpenFiles holds the files the app has open, by the number it was
// given for each.
type ptyFsOpenFiles struct {
	mu    sync.Mutex
	next  uint64
	files map[uint64]*ptyfsdocuments.File
}

func (o *ptyFsOpenFiles) add(f *ptyfsdocuments.File) (uint64, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.files == nil {
		o.files = map[uint64]*ptyfsdocuments.File{}
	}
	if len(o.files) >= ptyFsOpenFilesMax {
		return 0, fmt.Errorf("pty fs: %d files open already", ptyFsOpenFilesMax)
	}
	o.next++
	o.files[o.next] = f
	return o.next, nil
}

// ptyFsFileNumber parses the {file} path value.
func ptyFsFileNumber(r *http.Request) (uint64, error) {
	n, err := strconv.ParseUint(r.PathValue("file"), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("pty fs: bad file number: %w", err)
	}
	return n, nil
}

func (o *ptyFsOpenFiles) get(r *http.Request) (*ptyfsdocuments.File, error) {
	return o.take(r, false)
}

func (o *ptyFsOpenFiles) remove(r *http.Request) (*ptyfsdocuments.File, error) {
	return o.take(r, true)
}

// take returns the open file the request names, forgetting it when remove
// is set.
func (o *ptyFsOpenFiles) take(r *http.Request, remove bool) (*ptyfsdocuments.File, error) {
	n, err := ptyFsFileNumber(r)
	if err != nil {
		return nil, err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	f := o.files[n]
	if f == nil {
		return nil, fmt.Errorf("pty fs: file %d is not open: %w", n, fs.ErrNotExist)
	}
	if remove {
		delete(o.files, n)
	}
	return f, nil
}

// ptyFsDocuments returns this process's document provider, or nil.
func (hv *Hypervisor) ptyFsDocuments() *ptyfsdocuments.Provider {
	if hv.visor == nil {
		return nil
	}
	return hv.visor.opts.PtyFsDocuments
}

// ptyFsWithDocuments answers 503 when mounts are not documents here.
func (hv *Hypervisor) ptyFsWithDocuments(h func(http.ResponseWriter, *http.Request, *ptyfsdocuments.Provider)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := hv.ptyFsDocuments()
		if p == nil {
			httputil.WriteJSON(w, r, http.StatusServiceUnavailable, errors.New("pty fs mounts are not served as documents by this visor"))
			return
		}
		h(w, r, p)
	}
}

// ptyFsErrorWrite answers err with the status that says what kind it is.
func ptyFsErrorWrite(w http.ResponseWriter, r *http.Request, err error) {
	code := http.StatusBadGateway
	switch {
	case errors.Is(err, fs.ErrNotExist):
		code = http.StatusNotFound
	case errors.Is(err, fs.ErrPermission):
		code = http.StatusForbidden
	case errors.Is(err, fs.ErrExist):
		code = http.StatusConflict
	}
	httputil.WriteJSON(w, r, code, err)
}

func ptyFsDocumentOf(d ptyfsdocuments.Document) ptyFsDocument {
	return ptyFsDocument{
		ID:       d.ID,
		Name:     d.Name,
		Dir:      d.Dir,
		Size:     d.Size,
		ModTime:  d.ModTime.UnixMilli(),
		Writable: d.Writable,
	}
}

func (hv *Hypervisor) getPtyFsMounts() http.HandlerFunc {
	return hv.withCtx(hv.visorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		mounts, err := visorapi.PtyFsMountsRead(ctx.API)
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusInternalServerError, err)
			return
		}
		served := map[string]bool{}
		if p := hv.ptyFsDocuments(); p != nil && !ctx.remote {
			for _, root := range p.Roots() {
				served[root.ID] = true
			}
		}
		out := make([]ptyFsMountState, 0, len(mounts))
		for _, m := range mounts {
			id := ptyfsdocuments.RootID(m.Dir)
			out = append(out, ptyFsMountState{PtyFsMount: m, RootID: id, Served: served[id]})
		}
		httputil.WriteJSON(w, r, http.StatusOK, out)
	})
}

// postPtyFsMount saves a mount, replacing one at the same dir. The visor
// mounts it now and at every start.
func (hv *Hypervisor) postPtyFsMount() http.HandlerFunc {
	return hv.withCtx(hv.visorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		var m visorconfig.PtyFsMount
		if err := httputil.ReadJSON(r, &m); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, fmt.Errorf("malformed mount: %w", err))
			return
		}
		if m.RemoteRoot == "/" {
			m.RemoteRoot = ""
		}
		if m.Transport == visorconfig.PtyFsMountTransportAuto {
			m.Transport = ""
		}
		if err := ptyFsMountsValidate([]visorconfig.PtyFsMount{m}); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, err)
			return
		}
		mounts, err := visorapi.PtyFsMountsRead(ctx.API)
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusInternalServerError, err)
			return
		}
		if err := visorapi.PtyFsMountsWrite(ctx.API, visorapi.PtyFsMountsUpsert(mounts, m)); err != nil {
			httputil.WriteJSON(w, r, http.StatusInternalServerError, err)
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, m)
	})
}

// deletePtyFsMount removes the saved mount at ?dir=; the visor unmounts it.
func (hv *Hypervisor) deletePtyFsMount() http.HandlerFunc {
	return hv.withCtx(hv.visorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		mounts, err := visorapi.PtyFsMountsRead(ctx.API)
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusInternalServerError, err)
			return
		}
		mounts, err = visorapi.PtyFsMountsRemove(mounts, r.URL.Query().Get("dir"))
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusNotFound, err)
			return
		}
		if err := visorapi.PtyFsMountsWrite(ctx.API, mounts); err != nil {
			httputil.WriteJSON(w, r, http.StatusInternalServerError, err)
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, true)
	})
}

func (hv *Hypervisor) getPtyFsStatus() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		httputil.WriteJSON(w, r, http.StatusOK, ptyFsStatus{
			Documents:        hv.ptyFsDocuments() != nil,
			WhitelistCommand: "skywire cli pty whitelist add " + hv.c.PK.Hex(),
		})
	}
}

func (hv *Hypervisor) getPtyFsRoots() http.HandlerFunc {
	return hv.ptyFsWithDocuments(func(w http.ResponseWriter, r *http.Request, p *ptyfsdocuments.Provider) {
		out := ptyFsRoots{Generation: p.RootsGeneration(), Roots: []ptyFsRoot{}}
		for _, root := range p.Roots() {
			out.Roots = append(out.Roots, ptyFsRoot(root))
		}
		httputil.WriteJSON(w, r, http.StatusOK, out)
	})
}

func (hv *Hypervisor) getPtyFsDocument() http.HandlerFunc {
	return hv.ptyFsWithDocuments(func(w http.ResponseWriter, r *http.Request, p *ptyfsdocuments.Provider) {
		d, err := p.Document(r.URL.Query().Get("id"))
		if err != nil {
			ptyFsErrorWrite(w, r, err)
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, ptyFsDocumentOf(d))
	})
}

func (hv *Hypervisor) getPtyFsChildren() http.HandlerFunc {
	return hv.ptyFsWithDocuments(func(w http.ResponseWriter, r *http.Request, p *ptyfsdocuments.Provider) {
		docs, err := p.Children(r.URL.Query().Get("id"))
		if errors.Is(err, ptyfsdocuments.ErrLoading) {
			// The listing goes on; the app shows it loading and asks again.
			httputil.WriteJSON(w, r, http.StatusAccepted, err)
			return
		}
		if err != nil {
			ptyFsErrorWrite(w, r, err)
			return
		}
		out := make([]ptyFsDocument, 0, len(docs))
		for _, d := range docs {
			out = append(out, ptyFsDocumentOf(d))
		}
		httputil.WriteJSON(w, r, http.StatusOK, out)
	})
}

// getPtyFsChild answers whether ?id= is inside the directory ?parent_id=.
func (hv *Hypervisor) getPtyFsChild() http.HandlerFunc {
	return hv.ptyFsWithDocuments(func(w http.ResponseWriter, r *http.Request, p *ptyfsdocuments.Provider) {
		q := r.URL.Query()
		httputil.WriteJSON(w, r, http.StatusOK, p.IsChild(q.Get("parent_id"), q.Get("id")))
	})
}

func (hv *Hypervisor) postPtyFsCreate() http.HandlerFunc {
	return hv.ptyFsWithDocuments(func(w http.ResponseWriter, r *http.Request, p *ptyfsdocuments.Provider) {
		var req ptyFsCreateRequest
		if err := httputil.ReadJSON(r, &req); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, err)
			return
		}
		id, err := p.Create(req.ParentID, req.Name, req.Dir)
		if err != nil {
			ptyFsErrorWrite(w, r, err)
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, ptyFsDocumentIDReply{ID: id})
	})
}

func (hv *Hypervisor) postPtyFsDelete() http.HandlerFunc {
	return hv.ptyFsWithDocuments(func(w http.ResponseWriter, r *http.Request, p *ptyfsdocuments.Provider) {
		var req ptyFsDeleteRequest
		if err := httputil.ReadJSON(r, &req); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, err)
			return
		}
		if err := p.Delete(req.ID); err != nil {
			ptyFsErrorWrite(w, r, err)
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, true)
	})
}

func (hv *Hypervisor) postPtyFsRename() http.HandlerFunc {
	return hv.ptyFsWithDocuments(func(w http.ResponseWriter, r *http.Request, p *ptyfsdocuments.Provider) {
		var req ptyFsRenameRequest
		if err := httputil.ReadJSON(r, &req); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, err)
			return
		}
		id, err := p.Rename(req.ID, req.Name)
		if err != nil {
			ptyFsErrorWrite(w, r, err)
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, ptyFsDocumentIDReply{ID: id})
	})
}

func (hv *Hypervisor) postPtyFsFileOpen() http.HandlerFunc {
	return hv.ptyFsWithDocuments(func(w http.ResponseWriter, r *http.Request, p *ptyfsdocuments.Provider) {
		var req ptyFsOpenRequest
		if err := httputil.ReadJSON(r, &req); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, err)
			return
		}
		f, err := p.Open(req.ID, req.Mode)
		if err != nil {
			ptyFsErrorWrite(w, r, err)
			return
		}
		size, err := f.Size()
		if err != nil {
			_ = f.Close() //nolint:errcheck
			ptyFsErrorWrite(w, r, err)
			return
		}
		n, err := hv.ptyFsFiles.add(f)
		if err != nil {
			_ = f.Close() //nolint:errcheck
			httputil.WriteJSON(w, r, http.StatusServiceUnavailable, err)
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, ptyFsOpenReply{File: n, Size: size, Writable: f.Writable()})
	})
}

// getPtyFsFileRead answers up to ?length= bytes at ?offset=. A shorter
// answer means the end of the file.
func (hv *Hypervisor) getPtyFsFileRead() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f, err := hv.ptyFsFiles.get(r)
		if err != nil {
			ptyFsErrorWrite(w, r, err)
			return
		}
		q := r.URL.Query()
		offset, err := strconv.ParseInt(q.Get("offset"), 10, 64)
		if err != nil || offset < 0 {
			httputil.WriteJSON(w, r, http.StatusBadRequest, errors.New("pty fs: bad offset"))
			return
		}
		length, err := strconv.Atoi(q.Get("length"))
		if err != nil || length < 0 || length > ptyFsReadMax {
			httputil.WriteJSON(w, r, http.StatusBadRequest, fmt.Errorf("pty fs: length must be 0 to %d", ptyFsReadMax))
			return
		}
		buf := make([]byte, length)
		n, err := f.ReadAt(buf, offset)
		if err != nil && !errors.Is(err, io.EOF) {
			ptyFsErrorWrite(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.Itoa(n))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(buf[:n]) //nolint:errcheck
	}
}

// putPtyFsFileWrite writes the body at ?offset=.
func (hv *Hypervisor) putPtyFsFileWrite() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f, err := hv.ptyFsFiles.get(r)
		if err != nil {
			ptyFsErrorWrite(w, r, err)
			return
		}
		offset, err := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
		if err != nil || offset < 0 {
			httputil.WriteJSON(w, r, http.StatusBadRequest, errors.New("pty fs: bad offset"))
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, ptyFsReadMax+1))
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, err)
			return
		}
		if len(body) > ptyFsReadMax {
			httputil.WriteJSON(w, r, http.StatusRequestEntityTooLarge, fmt.Errorf("pty fs: write more than %d bytes", ptyFsReadMax))
			return
		}
		n, err := f.WriteAt(body, offset)
		if err != nil {
			ptyFsErrorWrite(w, r, err)
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, ptyFsWriteReply{Written: n})
	}
}

func (hv *Hypervisor) getPtyFsFileSize() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f, err := hv.ptyFsFiles.get(r)
		if err != nil {
			ptyFsErrorWrite(w, r, err)
			return
		}
		size, err := f.Size()
		if err != nil {
			ptyFsErrorWrite(w, r, err)
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, ptyFsSizeReply{Size: size})
	}
}

func (hv *Hypervisor) postPtyFsFileSync() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f, err := hv.ptyFsFiles.get(r)
		if err != nil {
			ptyFsErrorWrite(w, r, err)
			return
		}
		if err := f.Sync(); err != nil {
			ptyFsErrorWrite(w, r, err)
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, true)
	}
}

func (hv *Hypervisor) deletePtyFsFile() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f, err := hv.ptyFsFiles.remove(r)
		if err != nil {
			ptyFsErrorWrite(w, r, err)
			return
		}
		if err := f.Close(); err != nil {
			ptyFsErrorWrite(w, r, err)
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, true)
	}
}

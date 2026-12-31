//go:build !mobile

// Package visor pkg/visor/hypervisor_handlers_ui2_files.go c3-vis-core
package visor

// The Files tab lists the files of a visor, with upload, download, new
// folder, rename and delete, over the sftp of its pty.

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/0magnet/sftp"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/visor/ui2"
)

// ui2FilesIncluded shows the tab.
const ui2FilesIncluded = true

// ui2FilesSortCookie keeps the order that this browser chose for every folder and visor.
const ui2FilesSortCookie = "files-sort"

func ui2FilesSortOf(r *http.Request) ui2.FilesSort {
	if sort := ui2.FilesSort(r.URL.Query().Get("sort")); sort.Valid() {
		return sort
	}
	if cookie, err := r.Cookie(ui2FilesSortCookie); err == nil && ui2.FilesSort(cookie.Value).Valid() {
		return ui2.FilesSort(cookie.Value)
	}
	return "name"
}

// ui2FilesShownMax bounds the rows of one page.
const ui2FilesShownMax = 2000

func (hv *Hypervisor) ui2FilesRoutes(r *httputil.Router) {
	r.Get("/visors/{pk}/files", hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		if sort := ui2.FilesSort(r.URL.Query().Get("sort")); sort.Valid() {
			http.SetCookie(w, &http.Cookie{Name: ui2FilesSortCookie, Value: string(sort), Path: "/", MaxAge: 365 * 24 * 60 * 60, HttpOnly: true, SameSite: http.SameSiteLaxMode}) //nolint:gosec // no secret
		}
		hv.render(w, r, ui2.FilesPage(hv.ui2FilesOf(r, ctx, r.URL.Query().Get("path"), r.URL.Query().Get("user"))))
	}))
	r.Get("/visors/{pk}/files/places", hv.withCtx(hv.ui2VisorCtx, hv.ui2FilesPlaces))
	r.Get("/visors/{pk}/files/download", hv.ui2FilesDownload)
	r.Get("/visors/{pk}/files/downloads", hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		hv.render(w, r, ui2.FilesDownloads(r.PathValue("pk"), hv.fileDownloads.Of(ctx.Addr.PK, time.Now())))
	}))
	r.Post("/visors/{pk}/files/upload", hv.ui2FilesUpload)
	r.Post("/visors/{pk}/files/{op}", hv.ui2FilesEdit())
}

func ui2FilesKey(ctx *httpCtx, user string) fileSessionKey {
	return fileSessionKey{pk: ctx.Addr.PK, user: strings.TrimSpace(user)}
}

func (hv *Hypervisor) ui2FilesUse(ctx *httpCtx, user string, f func(*fileSession) error) error {
	if ctx.rec != nil {
		return errUI2FilesAsleep
	}
	key := ui2FilesKey(ctx, user)
	return hv.fileSessions.Use(key, func() (*fileSession, error) { return hv.fileSessionOpen(key) },
		func(session *fileSession) bool { return hv.fileSessionBetterLink(key, session) }, f)
}

// ui2FilesOf reads the folder at dir. An empty dir is where the visor runs.
func (hv *Hypervisor) ui2FilesOf(r *http.Request, ctx *httpCtx, dir, user string) ui2.Files {
	page := ui2.Files{PK: r.PathValue("pk"), User: strings.TrimSpace(user), Path: dir, Sort: ui2FilesSortOf(r)}
	err := hv.ui2FilesUse(ctx, user, func(session *fileSession) error {
		page.Root, page.Link = session.root, session.link
		full, err := session.RealPath(ui2FilesPathOr(dir, "."))
		if err != nil {
			return err
		}
		page.Path = full
		found, err := session.ReadDirContext(r.Context(), full)
		if err != nil {
			return err
		}
		page.Entries, page.Left = ui2FilesEntriesOf(session.Client, full, found, page.Sort)
		return nil
	})
	page.Err = hv.ui2ErrorText(r, err)
	return page
}

func ui2FilesPathOr(dir, fallback string) string {
	if dir == "" {
		return fallback
	}
	return dir
}

// ui2FilesEntriesOf sorts the entries and says how many it left out.
func ui2FilesEntriesOf(client *sftp.Client, dir string, found []fs.FileInfo, sort ui2.FilesSort) ([]ui2.FilesEntry, int) {
	entries := make([]ui2.FilesEntry, len(found))
	for i, file := range found {
		entries[i] = ui2.FilesEntry{
			Name: file.Name(), Path: path.Join(dir, file.Name()), Folder: file.IsDir(), Link: file.Mode()&fs.ModeSymlink != 0,
			Size: uint64(max(file.Size(), 0)), Modified: file.ModTime(), Mode: file.Mode().String(), //nolint:gosec
		}
	}
	sort.Apply(entries)
	shown := entries[:min(len(entries), ui2FilesShownMax)]
	// A link is a folder when it leads to one.
	var wait sync.WaitGroup
	slots := make(chan struct{}, 16)
	for i := range shown {
		if !shown[i].Link {
			continue
		}
		wait.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wait.Done() }()
			if target, err := client.Stat(shown[i].Path); err == nil {
				shown[i].Folder = target.IsDir()
			}
		}()
	}
	wait.Wait()
	return shown, len(entries) - len(shown)
}

// ui2FilesEdit makes, renames and deletes, and answers with the folder.
func (hv *Hypervisor) ui2FilesEdit() http.HandlerFunc {
	return hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		if err := r.ParseForm(); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, err)
			return
		}
		op, dir, user := r.PathValue("op"), r.PostForm.Get("path"), r.PostForm.Get("user")
		name, to := r.PostForm.Get("name"), strings.TrimSpace(r.PostForm.Get("to"))
		done := map[string]string{"mkdir": "files.made", "rename": "files.renamed", "delete": "files.deleted", "rename-open": "", "list": ""}
		toast, known := done[op]
		if !known {
			http.NotFound(w, r)
			return
		}
		var err error
		if toast != "" {
			err = hv.ui2FilesUse(ctx, user, func(session *fileSession) error {
				return ui2FilesApply(session.Client, op, dir, name, to)
			})
		}
		page := hv.ui2FilesOf(r, ctx, dir, user)
		if op == "rename-open" || op == "rename" && err != nil {
			page.Rename = name
		}
		switch {
		case err != nil:
			hv.render(w, r, ui2.FilesSection(page), ui2.Toast(hv.ui2ErrorText(r, err), true))
		case toast != "":
			hv.render(w, r, ui2.FilesSection(page), ui2.Toast(hv.ui2T(r, toast), false))
		default:
			hv.render(w, r, ui2.FilesSection(page))
		}
	})
}

func ui2FilesApply(client *sftp.Client, op, dir, name, to string) error {
	if !path.IsAbs(dir) {
		return errUI2FilesName
	}
	if op == "mkdir" {
		name = strings.TrimSpace(name)
	}
	if !ui2FilesNameValid(name) {
		return errUI2FilesName
	}
	at := path.Join(dir, name)
	switch op {
	case "mkdir":
		if _, err := client.Lstat(at); err == nil {
			return errUI2FilesTaken
		}
		return client.Mkdir(at)
	case "rename":
		if !ui2FilesNameValid(to) {
			return errUI2FilesName
		}
		if to == name {
			return nil
		}
		if _, err := client.Lstat(path.Join(dir, to)); err == nil {
			return errUI2FilesTaken
		}
		return client.Rename(at, path.Join(dir, to))
	case "delete":
		return client.RemoveAll(at)
	}
	return errUI2UnknownAction
}

// ui2FilesNameValid reports whether name is one part of a path.
func ui2FilesNameValid(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\x00")
}

// ui2FilesTransfer opens a session of its own, so that a long copy neither
// ends with the page's session nor slows it down.
func (hv *Hypervisor) ui2FilesTransfer(w http.ResponseWriter, r *http.Request, user string) (*fileSession, bool) {
	ctx, ok := hv.ui2VisorCtx(w, r)
	if !ok {
		return nil, false
	}
	err := error(errUI2FilesAsleep)
	if ctx.rec == nil {
		var session *fileSession
		if session, err = hv.fileSessionOpen(ui2FilesKey(ctx, user)); err == nil {
			// The time left is for removing the partial file of a canceled upload.
			context.AfterFunc(r.Context(), func() {
				time.AfterFunc(ui2FilesCancelWait, func() { _ = session.Close() }) //nolint:errcheck
			})
			return session, true
		}
	}
	http.Error(w, hv.ui2ErrorText(r, err), http.StatusBadGateway)
	return nil, false
}

// ui2FilesDownload sends a file as it is, and a folder or the entries of it named by "name"
// as a zip file.
func (hv *Hypervisor) ui2FilesDownload(w http.ResponseWriter, r *http.Request) {
	ui2FilesTimeoutsClear(w)
	from := path.Clean(r.URL.Query().Get("path"))
	var pk cipher.PubKey
	if err := pk.Set(r.PathValue("pk")); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	picked := r.URL.Query()["name"]
	if slices.ContainsFunc(picked, func(name string) bool { return !ui2FilesNameValid(name) }) {
		http.Error(w, hv.ui2ErrorText(r, errUI2FilesName), http.StatusBadRequest)
		return
	}
	download, end := hv.fileDownloads.Begin(pk, path.Base(from))
	defer end()
	to := download.Writer(w)
	session, ok := hv.ui2FilesTransfer(w, r, r.URL.Query().Get("user"))
	if !ok {
		return
	}
	defer session.Close() //nolint:errcheck
	stat, err := session.Stat(from)
	if err != nil || !path.IsAbs(from) {
		http.Error(w, hv.ui2ErrorText(r, errors.Join(err)), http.StatusNotFound)
		return
	}
	name := path.Base(from)
	if name == "/" {
		name = "files"
	}
	header := w.Header()
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Content-Type", "application/octet-stream")
	if stat.IsDir() {
		header.Set("Content-Type", "application/zip")
		header.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name + ".zip"}))
		if err := ui2FilesZip(to, session.Client, from, name, picked); err != nil {
			hv.logger.WithError(err).Info("A folder was not sent completely.")
			panic(http.ErrAbortHandler) // the browser then shows a failed download
		}
		return
	}
	if !stat.Mode().IsRegular() {
		http.Error(w, hv.ui2T(r, "files.not-a-file"), http.StatusBadRequest)
		return
	}
	file, err := session.Open(from)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	defer file.Close() //nolint:errcheck
	header.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	// Files in /proc have content and the size 0.
	if size := stat.Size(); size > 0 {
		header.Set("Content-Length", strconv.FormatInt(size, 10))
		download.size.Store(size)
		err = ui2FilesSend(to, file, size)
	} else {
		_, err = io.Copy(to, file)
	}
	if err != nil {
		hv.logger.WithError(err).Info("A file was not sent completely.")
		panic(http.ErrAbortHandler)
	}
}

// ui2FilesTimeoutsClear lifts the web server's limits of 5 and 10 seconds for this request.
// A copy takes as long as it takes, and a browser can pause it.
func ui2FilesTimeoutsClear(w http.ResponseWriter) {
	control := http.NewResponseController(w)
	_ = control.SetReadDeadline(time.Time{})  //nolint:errcheck // a test recorder has none
	_ = control.SetWriteDeadline(time.Time{}) //nolint:errcheck
}

// ui2FilesSend sends size bytes of file. An io.LimitReader around the file would
// hide its WriteTo, which asks the peer for many pieces at once.
func ui2FilesSend(w io.Writer, file io.WriterTo, size int64) error {
	limited := &ui2FilesLimit{to: w, left: size}
	_, err := file.WriteTo(limited)
	if limited.left == 0 && errors.Is(err, io.ErrShortWrite) {
		return nil
	}
	return err
}

// ui2FilesLimit passes left bytes on and refuses the rest, as of a file that grew.
type ui2FilesLimit struct {
	to   io.Writer
	left int64
}

func (l *ui2FilesLimit) Write(b []byte) (int, error) {
	over := int64(len(b)) > l.left
	if over {
		b = b[:l.left]
	}
	n, err := l.to.Write(b)
	l.left -= int64(n)
	if err == nil && over {
		err = io.ErrShortWrite
	}
	return n, err
}

// ui2FilesZip writes the folder from, or only the picked entries of it, without following
// links. What cannot be read is left out and named in a file of its own.
func ui2FilesZip(w io.Writer, client *sftp.Client, from, name string, picked []string) error {
	archive := zip.NewWriter(w)
	var unread []string
	if len(picked) == 0 {
		picked = []string{""}
	}
	for _, entry := range picked {
		left, err := ui2FilesZipAdd(archive, client, from, path.Join(from, entry), name)
		if err != nil {
			return err
		}
		unread = append(unread, left...)
	}
	if len(unread) > 0 {
		entry, err := archive.Create(path.Join(name, "NOT-INCLUDED.txt"))
		if err != nil {
			return err
		}
		if _, err := io.WriteString(entry, strings.Join(unread, "\n")+"\n"); err != nil {
			return err
		}
	}
	return archive.Close()
}

// ui2FilesZipAdd adds root, which is the folder from or in it, and returns what it could not read.
func ui2FilesZipAdd(archive *zip.Writer, client *sftp.Client, from, root, name string) ([]string, error) {
	var unread []string
	for walk := client.Walk(root); walk.Step(); {
		at, stat := walk.Path(), walk.Stat()
		if walk.Err() != nil {
			unread = append(unread, at+": "+walk.Err().Error())
			continue
		}
		if !stat.IsDir() && !stat.Mode().IsRegular() {
			if at == root {
				unread = append(unread, at+": "+stat.Mode().Type().String())
			}
			continue
		}
		header := &zip.FileHeader{Name: path.Join(name, strings.TrimPrefix(at, from)), Method: zip.Deflate, Modified: stat.ModTime()}
		header.SetMode(stat.Mode())
		if stat.IsDir() {
			header.Name += "/"
			if _, err := archive.CreateHeader(header); err != nil {
				return nil, err
			}
			continue
		}
		file, err := client.Open(at)
		if err != nil {
			unread = append(unread, at+": "+err.Error())
			continue
		}
		entry, err := archive.CreateHeader(header)
		if err == nil {
			_, err = io.Copy(entry, file)
		}
		_ = file.Close() //nolint:errcheck
		if err != nil {
			return nil, err
		}
	}
	return unread, nil
}

// ui2FilesCancelWait is how long a canceled upload may take to end on a slow connection.
const ui2FilesCancelWait = 2 * time.Minute

// ui2FilesUpload writes the files of the form as they arrive. The fields
// path, user and replace come before them.
func (hv *Hypervisor) ui2FilesUpload(w http.ResponseWriter, r *http.Request) {
	ui2FilesTimeoutsClear(w)
	form, err := r.MultipartReader()
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, ok := hv.ui2VisorCtx(w, r)
	if !ok {
		return
	}
	fields := map[string]string{}
	written, err := hv.ui2FilesReceive(ctx, r, form, fields)
	if err != nil {
		// A browser that is still sending reads no answer, so take the rest of the files first.
		_, _ = io.Copy(io.Discard, r.Body) //nolint:errcheck
	}
	page := hv.ui2FilesOf(r, ctx, fields["path"], fields["user"])
	switch {
	case err != nil:
		hv.render(w, r, ui2.FilesSection(page), ui2.Toast(hv.ui2ErrorText(r, err), true))
	case written == 0:
		hv.render(w, r, ui2.FilesSection(page), ui2.Toast(hv.ui2ErrorText(r, errUI2NothingChosen), true))
	default:
		hv.render(w, r, ui2.FilesSection(page), ui2.Toast(hv.ui2T(r, "files.uploaded", "count", strconv.Itoa(written)), false))
	}
}

func (hv *Hypervisor) ui2FilesReceive(ctx *httpCtx, r *http.Request, form *multipart.Reader, fields map[string]string) (int, error) {
	if ctx.rec != nil {
		return 0, errUI2FilesAsleep
	}
	var session *fileSession
	written := 0
	for {
		part, err := form.NextPart()
		if errors.Is(err, io.EOF) {
			return written, nil
		}
		if err != nil {
			return written, err
		}
		if part.FileName() == "" {
			if part.FormName() != "file" {
				value, err := io.ReadAll(io.LimitReader(part, 8<<10))
				if err != nil {
					return written, err
				}
				fields[part.FormName()] = string(value)
			}
			continue
		}
		if session == nil {
			if session, err = hv.fileSessionOpen(ui2FilesKey(ctx, fields["user"])); err != nil {
				return written, err
			}
			defer session.Close() //nolint:errcheck
			// The time left is for removing the partial file of a canceled upload.
			context.AfterFunc(r.Context(), func() {
				time.AfterFunc(ui2FilesCancelWait, func() { _ = session.Close() }) //nolint:errcheck
			})
		}
		if err := ui2FilesWrite(session.Client, fields["path"], part.FileName(), fields["replace"] != "", part); err != nil {
			return written, err
		}
		written++
	}
}

// ui2FilesWrite writes to a file beside the final one and renames it, so that
// an upload that is cut off leaves an existing file as it was.
func ui2FilesWrite(client *sftp.Client, dir, name string, replace bool, content io.Reader) error {
	if !path.IsAbs(dir) || !ui2FilesNameValid(name) {
		return errUI2FilesName
	}
	at := path.Join(dir, name)
	existing, err := client.Lstat(at)
	if err == nil && (!replace || !existing.Mode().IsRegular()) {
		return errUI2FilesTaken
	}
	// An own name, so that ending a canceled upload does not remove the file of the next one.
	partial := path.Join(dir, "."+name+"."+rand.Text()[:6]+".skywire-part")
	file, err := client.OpenFile(partial, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return err
	}
	// The size is not known, so ReadFrom would wait for the reply to each block.
	_, err = file.ReadFromWithConcurrency(content, 0)
	err = errors.Join(err, file.Close())
	if err == nil && existing != nil {
		err = client.Chmod(partial, existing.Mode().Perm())
	}
	if err == nil && existing != nil {
		if err = client.PosixRename(partial, at); err != nil {
			err = errors.Join(client.Remove(at), client.Rename(partial, at))
		}
	} else if err == nil {
		err = client.Rename(partial, at)
	}
	if err != nil {
		_ = client.Remove(partial) //nolint:errcheck
	}
	return err
}

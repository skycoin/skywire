//go:build android && cgo

// Package commands cmd/skywire/commands/sh_window_documents_android.go c4-vis-cli
package commands

import (
	"errors"

	"github.com/0magnet/gio/app"
	_ "github.com/0magnet/gio/app/permission/documents" // declares the provider in the APK

	cliptyfs "github.com/skycoin/skywire/cmd/skywire-cli/commands/ptyfs"
	"github.com/skycoin/skywire/pkg/ptyfsdocuments"
)

// documentsProviderStart shows every pty fs mount of this process, saved or
// started with pty fs mount, in the Files app through Gio's documents
// provider.
func documentsProviderStart() {
	d := cliptyfs.Documents
	d.RootsChangedNotify(app.DocumentsRootsChanged)
	d.ChildrenChangedNotify(app.DocumentsChildrenChanged)
	app.DocumentsProviderSet(&app.DocumentsProvider{
		Roots: func() []app.DocumentRoot {
			var out []app.DocumentRoot
			for _, r := range d.Roots() {
				out = append(out, app.DocumentRoot{ID: r.ID, DocumentID: r.DocumentID, Title: r.Title, Summary: r.Summary, Writable: r.Writable})
			}
			return out
		},
		Document: func(id string) (app.Document, error) {
			doc, err := d.Document(id)
			return documentToGio(doc), err
		},
		Children: func(id string) ([]app.Document, error) {
			docs, err := d.Children(id)
			if errors.Is(err, ptyfsdocuments.ErrLoading) {
				err = app.DocumentsLoading
			}
			out := make([]app.Document, 0, len(docs))
			for _, doc := range docs {
				out = append(out, documentToGio(doc))
			}
			return out, err
		},
		Open: func(id, mode string) (app.DocumentFile, error) {
			f, err := d.Open(id, mode)
			if err != nil {
				return app.DocumentFile{}, err
			}
			df := app.DocumentFile{Size: f.Size, ReadAt: f.ReadAt, Sync: f.Sync, Close: f.Close}
			if f.Writable() {
				df.WriteAt = f.WriteAt
			}
			return df, nil
		},
		Create:  d.Create,
		Delete:  d.Delete,
		Rename:  d.Rename,
		IsChild: d.IsChild,
	})
}

func documentToGio(doc ptyfsdocuments.Document) app.Document {
	return app.Document{ID: doc.ID, Name: doc.Name, Dir: doc.Dir, Size: doc.Size, ModTime: doc.ModTime, Writable: doc.Writable}
}

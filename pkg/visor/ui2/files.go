// Package ui2 pkg/visor/ui2/files.go c3-vis-core
package ui2

import (
	"context"
	"net/url"
	"path"
	"strings"
	"time"
)

// Files is one folder of the Files tab.
type Files struct {
	PK string
	// User is the account asked for, or empty for the one the visor gives.
	User string
	// Root is true when the files are read and written as root.
	Root bool
	// Link is empty for the files of this visor.
	Link    FilesLink
	Path    string
	Entries []FilesEntry
	// Left is how many entries are not shown.
	Left int
	// Rename is the name of the entry shown as a rename form.
	Rename string
	Err    string
}

// FilesLink is the way to the visor of the files, and the key of its text.
type FilesLink string

const (
	// FilesLinkDirect is one transport between the two visors.
	FilesLinkDirect FilesLink = "files.link-direct"
	// FilesLinkRoute goes through other visors.
	FilesLinkRoute FilesLink = "files.link-route"
	// FilesLinkDmsg goes through a DMSG server.
	FilesLinkDmsg FilesLink = "files.link-dmsg"
)

// FilesEntry is a file or folder in Files.
type FilesEntry struct {
	Name     string
	Path     string
	Folder   bool
	Link     bool
	Size     uint64
	Modified time.Time
	Mode     string
}

func (f Files) url(op string) string { return VisorURL(f.PK, "files") + op }

// at is the page of the folder at dir.
func (f Files) at(dir string) string { return f.url("?" + f.query(dir)) }

func (f Files) download(at string) string { return f.url("/download?" + f.query(at)) }

func (f Files) query(at string) string {
	values := url.Values{"path": {at}}
	if f.User != "" {
		values.Set("user", f.User)
	}
	return values.Encode()
}

// values are the form fields of a button for the entry called name.
func (f Files) values(name string) string {
	return jsonVals(map[string]string{"path": f.Path, "user": f.User, "name": name})
}

// filesStep is a folder on the way to the one shown.
type filesStep struct{ Name, Path string }

// steps leads from the top folder to the one shown.
func (f Files) steps() []filesStep {
	steps := []filesStep{{"/", "/"}}
	if !path.IsAbs(f.Path) {
		return steps
	}
	at := "/"
	for _, name := range strings.Split(strings.Trim(path.Clean(f.Path), "/"), "/") {
		if name != "" {
			at = path.Join(at, name)
			steps = append(steps, filesStep{name, at})
		}
	}
	return steps
}

func (e FilesEntry) icon() string {
	if e.Folder {
		return "folder"
	}
	return "description"
}

func (e FilesEntry) size() string {
	if e.Folder {
		return ""
	}
	return Bytes(e.Size)
}

func filesDeleteQuestion(ctx context.Context, e FilesEntry) string {
	if e.Folder && !e.Link {
		return T(ctx, "files.delete-folder", "name", e.Name)
	}
	return T(ctx, "files.delete-file", "name", e.Name)
}

// FilesPlace is a drive or folder to open with one click.
type FilesPlace struct {
	Name, Path string
	// Start is the folder where the visor runs.
	Start bool
	// Shared is the shared storage of an Android device.
	Shared bool
}

func (p FilesPlace) title(ctx context.Context) string {
	switch {
	case p.Start:
		return T(ctx, "files.place-start")
	case p.Shared:
		return T(ctx, "files.place-shared")
	}
	return p.Name
}

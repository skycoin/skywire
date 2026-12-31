// Package ui2 pkg/visor/ui2/files.go c3-vis-core
package ui2

import (
	"cmp"
	"context"
	"net/url"
	"path"
	"slices"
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
	Sort    FilesSort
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

// FilesSort is a column name of filesColumns, with a "-" in front for the other direction.
type FilesSort string

// filesColumns are the columns that sort, and the keys of their texts.
var filesColumns = []struct{ Name, Text string }{
	{"name", "files.name"}, {"kind", "files.kind"}, {"size", "files.size"}, {"modified", "files.modified"},
}

// Valid reports whether s names a column.
func (s FilesSort) Valid() bool {
	for _, column := range filesColumns {
		if column.Name == s.column() {
			return true
		}
	}
	return false
}

func (s FilesSort) column() string { return strings.TrimPrefix(string(s), "-") }

func (s FilesSort) reverse() bool { return strings.HasPrefix(string(s), "-") }

// next is the order after a click on column. Large and new files come first at once.
func (s FilesSort) next(column string) FilesSort {
	first := column == "size" || column == "modified"
	if s.column() == column {
		first = !s.reverse()
	}
	if first {
		return FilesSort("-" + column)
	}
	return FilesSort(column)
}

func (s FilesSort) icon(column string) string {
	switch {
	case s.column() != column:
		return ""
	case s.reverse():
		return "arrow_downward"
	}
	return "arrow_upward"
}

func (s FilesSort) aria(column string) string {
	switch {
	case s.column() != column:
		return "none"
	case s.reverse():
		return "descending"
	}
	return "ascending"
}

// Apply sorts entries, with the folders first and equal entries by name.
func (s FilesSort) Apply(entries []FilesEntry) {
	slices.SortFunc(entries, func(a, b FilesEntry) int {
		if a.Folder != b.Folder {
			if a.Folder {
				return -1
			}
			return 1
		}
		order := 0
		switch s.column() {
		case "kind":
			order = strings.Compare(a.kind(), b.kind())
		case "size":
			if !a.Folder {
				order = cmp.Compare(a.Size, b.Size)
			}
		case "modified":
			order = a.Modified.Compare(b.Modified)
		default:
			order = filesNamesCompare(a, b)
		}
		if s.reverse() {
			order = -order
		}
		if order == 0 {
			order = filesNamesCompare(a, b)
		}
		return order
	})
}

func filesNamesCompare(a, b FilesEntry) int {
	return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.Name, b.Name))
}

func (f Files) sortURL(column string) string {
	return f.at(f.Path) + "&sort=" + url.QueryEscape(string(f.Sort.next(column)))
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

// kind is the ending of a file name, or empty for a folder and a name without one.
func (e FilesEntry) kind() string {
	if e.Folder {
		return ""
	}
	ending := path.Ext(strings.TrimLeft(e.Name, "."))
	return strings.ToLower(strings.TrimPrefix(ending, "."))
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

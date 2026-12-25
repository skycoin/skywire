package receiver

import (
	"io/fs"
	"path"
	"strings"
)

// deleteFiles removes what is in the directories of the transfer but not in
// fileList. A name that the filter rules exclude stays, and so does the
// directory it is in.
//
// rsync/generator.c:do_delete_pass
func (rt *Transfer) deleteFiles(fileList []*File) error {
	if rt.IOErrors > 0 {
		rt.Logger.Printf("IO error encountered -- skipping file deletion")
		return nil
	}
	listed := make(map[string]bool, len(fileList)) // name to directory
	for _, f := range fileList {
		listed[f.Name] = f.FileMode().IsDir()
	}
	if listed["."] {
		rt.deleteInDir(".", listed)
		return nil
	}
	for _, f := range fileList {
		if f.FileMode().IsDir() && !strings.Contains(f.Name, "/") && rt.realDir(f.Name) {
			rt.deleteInDir(f.Name, listed)
		}
	}
	return nil
}

// realDir reports whether name is a directory and not a link to one.
func (rt *Transfer) realDir(name string) bool {
	st, err := rt.DestRoot.Lstat(name)
	return err == nil && st.IsDir()
}

func (rt *Transfer) entries(dir string) []fs.DirEntry {
	entries, err := fs.ReadDir(rt.DestRoot.FS(), dir)
	if err != nil {
		rt.Logger.Printf("reading %s for --delete failed: %v", dir, err)
	}
	return entries
}

func (rt *Transfer) deleteInDir(dir string, listed map[string]bool) {
	for _, entry := range rt.entries(dir) {
		name := path.Join(dir, entry.Name())
		listedDir, found := listed[name]
		switch {
		case found && listedDir && entry.IsDir():
			rt.deleteInDir(name, listed)
		case found:
			// The generator replaces it when its type differs.
		default:
			rt.deleteItem(name, entry.IsDir())
		}
	}
}

// deleteItem removes name with all that is in it and reports whether it is
// gone. An excluded name, or one that could not be removed, stays.
//
// rsync/delete.c:delete_item
func (rt *Transfer) deleteItem(name string, dir bool) bool {
	if rt.Filter.Excluded(name, dir) {
		return false
	}
	if rt.Opts.KeepPartial && path.Base(name) == partialDir {
		return false
	}
	if dir {
		empty := true
		for _, entry := range rt.entries(name) {
			if !rt.deleteItem(path.Join(name, entry.Name()), entry.IsDir()) {
				empty = false
			}
		}
		if !empty {
			rt.Logger.Printf("cannot delete non-empty directory: %s", name)
			return false
		}
	}
	if rt.Opts.Verbose || rt.Opts.DryRun {
		rt.Logger.Printf("deleting %s", name)
	}
	if rt.Opts.DryRun {
		return true
	}
	if err := rt.DestRoot.Remove(name); err != nil {
		rt.Logger.Printf("deleting %s failed: %v", name, err)
		return false
	}
	return true
}

// makeWay removes what is at name so that an item of another type can take
// its place. A directory with something in it goes only with --delete.
//
// rsync/delete.c:make_way_for_*
func (rt *Transfer) makeWay(name string, st fs.FileInfo) bool {
	if st.IsDir() && rt.Opts.DeleteMode {
		for _, entry := range rt.entries(name) {
			rt.deleteItem(path.Join(name, entry.Name()), entry.IsDir())
		}
	}
	if err := rt.DestRoot.Remove(name); err != nil {
		rt.Logger.Printf("could not make way for %s: %v", name, err)
		rt.skipped++
		return false
	}
	return true
}

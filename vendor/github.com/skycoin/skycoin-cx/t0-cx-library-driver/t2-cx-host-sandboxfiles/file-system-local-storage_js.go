//go:build js

package sandboxfiles

import (
	"encoding/base64"
	"strings"
	"syscall/js"

	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-core-filetable"
	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t1-cx-core-sandbox"
)

// fileSystemLocalStorageKeyPrefix starts the localStorage key of every file
// and directory, the program path after it. The value is "d" for a
// directory and "f" and the base64 of the content for a file.
const fileSystemLocalStorageKeyPrefix = "cx-file-system/"

// FileSystemLocalStorage is the wasm local storage backing, the ram disk
// written through to the localStorage of the js host after every change, so
// files outlive the page. It gives the same results as the ram disk.
type FileSystemLocalStorage struct {
	*sandbox.FileSystemMemory
	fileSystemLocalStorageStore js.Value
}

// fileSystemLocalStorageOpen loads the files the localStorage of the host
// holds into a ram disk that writes back to it.
func fileSystemLocalStorageOpen() (sandbox.FileSystem, *sandbox.FileError) {
	store := js.Global().Get("localStorage")
	if store.IsUndefined() || store.IsNull() {
		return nil, &sandbox.FileError{FileErrorCode: sandbox.FileErrorCodeSandboxRootMissing, FileErrorOperation: sandbox.FileOperationSandboxRootOpen, FileErrorText: sandbox.FileErrorReportText("the js host has no localStorage")}
	}
	fileSystem := &FileSystemLocalStorage{FileSystemMemory: sandbox.FileSystemMemoryMake(), fileSystemLocalStorageStore: store}
	for i := 0; i < store.Get("length").Int(); i++ {
		key := store.Call("key", i).String()
		keyPath, found := strings.CutPrefix(key, fileSystemLocalStorageKeyPrefix)
		if !found || keyPath == "." {
			continue
		}
		storedValue := store.Call("getItem", key).String()
		var content []byte
		if encoded, file := strings.CutPrefix(storedValue, "f"); file {
			var err error
			content, err = base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				return nil, sandbox.FileErrorWrap(sandbox.FileOperationSandboxRootOpen, key, err)
			}
		}
		fileSystem.FileSystemMemoryEntryWrite(sandbox.FileSystemPathText(keyPath), storedValue == "d", content)
	}
	return fileSystem, nil
}

// fileSystemLocalStorageSave writes the whole ram disk to localStorage,
// removing the keys of entries that are gone.
func (fileSystem *FileSystemLocalStorage) fileSystemLocalStorageSave() {
	store := fileSystem.fileSystemLocalStorageStore
	storedValues := map[string]string{}
	fileSystem.FileSystemMemoryEntriesVisit(func(programPath sandbox.FileSystemPathText, directory bool, content []byte) {
		storedValue := "d"
		if !directory {
			storedValue = "f" + base64.StdEncoding.EncodeToString(content)
		}
		storedValues[string(programPath)] = storedValue
	})
	var stale []string
	for i := 0; i < store.Get("length").Int(); i++ {
		key := store.Call("key", i).String()
		if keyPath, found := strings.CutPrefix(key, fileSystemLocalStorageKeyPrefix); found {
			if _, kept := storedValues[keyPath]; !kept {
				stale = append(stale, key)
			}
		}
	}
	for _, key := range stale {
		store.Call("removeItem", key)
	}
	for programPath, storedValue := range storedValues {
		store.Call("setItem", fileSystemLocalStorageKeyPrefix+programPath, storedValue)
	}
}

// FileSystemName names the local storage backing.
func (fileSystem *FileSystemLocalStorage) FileSystemName() sandbox.FileSystemLogName {
	return "localstorage"
}

// FileSystemFileOpen opens programPath on the ram disk and saves a created or
// truncated file.
func (fileSystem *FileSystemLocalStorage) FileSystemFileOpen(programPath sandbox.FileSystemPathText, flag int) (filetable.File, error) {
	file, err := fileSystem.FileSystemMemory.FileSystemFileOpen(programPath, flag)
	if err != nil {
		return nil, err
	}
	fileSystem.fileSystemLocalStorageSave()
	return &fileSystemLocalStorageFile{fileSystemLocalStorageFileMemory: file, fileSystemLocalStorageFileOwner: fileSystem}, nil
}

// FileSystemFileRemove removes programPath and saves.
func (fileSystem *FileSystemLocalStorage) FileSystemFileRemove(programPath sandbox.FileSystemPathText) error {
	return fileSystem.fileSystemLocalStorageSaveAfter(fileSystem.FileSystemMemory.FileSystemFileRemove(programPath))
}

// FileSystemDirectoryTreeCreate creates programPath and saves.
func (fileSystem *FileSystemLocalStorage) FileSystemDirectoryTreeCreate(programPath sandbox.FileSystemPathText) error {
	return fileSystem.fileSystemLocalStorageSaveAfter(fileSystem.FileSystemMemory.FileSystemDirectoryTreeCreate(programPath))
}

// FileSystemDirectoryTreeRemove removes programPath and saves.
func (fileSystem *FileSystemLocalStorage) FileSystemDirectoryTreeRemove(programPath sandbox.FileSystemPathText) error {
	return fileSystem.fileSystemLocalStorageSaveAfter(fileSystem.FileSystemMemory.FileSystemDirectoryTreeRemove(programPath))
}

// fileSystemLocalStorageSaveAfter saves when the change err reports worked.
func (fileSystem *FileSystemLocalStorage) fileSystemLocalStorageSaveAfter(err error) error {
	if err == nil {
		fileSystem.fileSystemLocalStorageSave()
	}
	return err
}

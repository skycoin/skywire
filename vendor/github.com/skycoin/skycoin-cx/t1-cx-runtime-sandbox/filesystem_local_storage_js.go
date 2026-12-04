//go:build js

package sandbox

import (
	"encoding/base64"
	"strings"
	"syscall/js"

	"github.com/skycoin/skycoin-cx/t0-cx-library-filetable"
)

// fileSystemLocalStorageKeyPrefix starts the localStorage key of every file
// and directory, the program path after it. The value is "d" for a
// directory and "f" and the base64 of the content for a file.
const fileSystemLocalStorageKeyPrefix = "cx-file-system/"

// FileSystemLocalStorage is the wasm local storage backing, the ram disk
// written through to the localStorage of the js host after every change, so
// files outlive the page. It gives the same results as the ram disk.
type FileSystemLocalStorage struct {
	*FileSystemMemory
	fileSystemLocalStorageStore js.Value
}

// fileSystemLocalStorageOpen loads the files the localStorage of the host
// holds into a ram disk that writes back to it.
func fileSystemLocalStorageOpen() (FileSystem, *FileError) {
	store := js.Global().Get("localStorage")
	if store.IsUndefined() || store.IsNull() {
		return nil, &FileError{FileErrorCode: FileErrorCodeSandboxRootMissing, FileErrorOperation: FileOperationSandboxRootOpen, FileErrorText: FileErrorReportText("the js host has no localStorage")}
	}
	fileSystem := &FileSystemLocalStorage{FileSystemMemory: FileSystemMemoryMake(), fileSystemLocalStorageStore: store}
	for i := 0; i < store.Get("length").Int(); i++ {
		key := store.Call("key", i).String()
		keyPath, found := strings.CutPrefix(key, fileSystemLocalStorageKeyPrefix)
		if !found || keyPath == "." {
			continue
		}
		storedValue := store.Call("getItem", key).String()
		node := &fileSystemMemoryNode{fileSystemMemoryNodeDirectory: storedValue == "d"}
		if encoded, file := strings.CutPrefix(storedValue, "f"); file {
			content, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				return nil, fileErrorFromFileSystemError(FileOperationSandboxRootOpen, []byte(key), err)
			}
			node.fileSystemMemoryNodeContent = content
		}
		fileSystem.fileSystemMemoryNodes[FileSystemPathText(keyPath)] = node
	}
	return fileSystem, nil
}

// fileSystemLocalStorageSave writes the whole ram disk to localStorage,
// removing the keys of entries that are gone.
func (fileSystem *FileSystemLocalStorage) fileSystemLocalStorageSave() {
	store := fileSystem.fileSystemLocalStorageStore
	var stale []string
	for i := 0; i < store.Get("length").Int(); i++ {
		key := store.Call("key", i).String()
		if keyPath, found := strings.CutPrefix(key, fileSystemLocalStorageKeyPrefix); found {
			if _, kept := fileSystem.fileSystemMemoryNodes[FileSystemPathText(keyPath)]; !kept {
				stale = append(stale, key)
			}
		}
	}
	for _, key := range stale {
		store.Call("removeItem", key)
	}
	for programPath, node := range fileSystem.fileSystemMemoryNodes {
		if programPath == "." {
			continue
		}
		storedValue := "d"
		if !node.fileSystemMemoryNodeDirectory {
			storedValue = "f" + base64.StdEncoding.EncodeToString(node.fileSystemMemoryNodeContent)
		}
		store.Call("setItem", fileSystemLocalStorageKeyPrefix+string(programPath), storedValue)
	}
}

// FileSystemName names the local storage backing.
func (fileSystem *FileSystemLocalStorage) FileSystemName() FileSystemLogName {
	return "localstorage"
}

// FileSystemFileOpen opens programPath on the ram disk and saves a created or
// truncated file.
func (fileSystem *FileSystemLocalStorage) FileSystemFileOpen(programPath FileSystemPathText, flag int) (filetable.File, error) {
	file, err := fileSystem.FileSystemMemory.FileSystemFileOpen(programPath, flag)
	if err != nil {
		return nil, err
	}
	fileSystem.fileSystemLocalStorageSave()
	return &fileSystemLocalStorageFile{fileSystemLocalStorageFileMemory: file.(*fileSystemMemoryFile), fileSystemLocalStorageFileOwner: fileSystem}, nil
}

// FileSystemFileRemove removes programPath and saves.
func (fileSystem *FileSystemLocalStorage) FileSystemFileRemove(programPath FileSystemPathText) error {
	return fileSystem.fileSystemLocalStorageSaveAfter(fileSystem.FileSystemMemory.FileSystemFileRemove(programPath))
}

// FileSystemDirectoryTreeCreate creates programPath and saves.
func (fileSystem *FileSystemLocalStorage) FileSystemDirectoryTreeCreate(programPath FileSystemPathText) error {
	return fileSystem.fileSystemLocalStorageSaveAfter(fileSystem.FileSystemMemory.FileSystemDirectoryTreeCreate(programPath))
}

// FileSystemDirectoryTreeRemove removes programPath and saves.
func (fileSystem *FileSystemLocalStorage) FileSystemDirectoryTreeRemove(programPath FileSystemPathText) error {
	return fileSystem.fileSystemLocalStorageSaveAfter(fileSystem.FileSystemMemory.FileSystemDirectoryTreeRemove(programPath))
}

// fileSystemLocalStorageSaveAfter saves when the change err reports worked.
func (fileSystem *FileSystemLocalStorage) fileSystemLocalStorageSaveAfter(err error) error {
	if err == nil {
		fileSystem.fileSystemLocalStorageSave()
	}
	return err
}

// fileSystemLocalStorageFile is an open file of the local storage backing,
// a ram disk file that saves after every write.
type fileSystemLocalStorageFile struct {
	fileSystemLocalStorageFileMemory *fileSystemMemoryFile
	fileSystemLocalStorageFileOwner  *FileSystemLocalStorage
}

func (file *fileSystemLocalStorageFile) Read(buffer []byte) (int, error) {
	return file.fileSystemLocalStorageFileMemory.Read(buffer)
}

func (file *fileSystemLocalStorageFile) Write(buffer []byte) (int, error) {
	count, err := file.fileSystemLocalStorageFileMemory.Write(buffer)
	if count > 0 {
		file.fileSystemLocalStorageFileOwner.fileSystemLocalStorageSave()
	}
	return count, err
}

func (file *fileSystemLocalStorageFile) Seek(offset int64, whence int) (int64, error) {
	return file.fileSystemLocalStorageFileMemory.Seek(offset, whence)
}

func (file *fileSystemLocalStorageFile) Sync() error {
	return file.fileSystemLocalStorageFileMemory.Sync()
}

func (file *fileSystemLocalStorageFile) Close() error {
	return file.fileSystemLocalStorageFileMemory.Close()
}

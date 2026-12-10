package sourceargs

import (
	"fmt"
	"io/ioutil"
	"os"
	"path/filepath"
	"strings"
)

// validatedSourceFile is hostpath.SourceFile. Both packages are tier 0, so
// this one cannot import it, and the caller passes hostpath.SourceFileNew.
type validatedSourceFile interface {
	Text() string
}

// Parse is ProjectDirectoryParse with a sourceFileNew that does not take
// the directory argument a file was found in.
func Parse[SourceFile validatedSourceFile](args []string, alsoSubdirs bool, sourceFileNew func(pathText string) (SourceFile, error)) (cxArgs []string, sourceFiles []SourceFile, sourceCode []*os.File, err error) {
	return ProjectDirectoryParse(args, alsoSubdirs, func(_ string, pathText string) (SourceFile, error) { return sourceFileNew(pathText) })
}

// ProjectDirectoryParse splits args into "++" cx flags and .cx source files.
// A directory argument adds every .cx file in it, and in its subdirectories
// when alsoSubdirs is set. Every source file path passes sourceFileNew with
// the directory argument it was found in, its project folder, or "" for a
// file argument, as hostpath.SourceFileInDirectoryNew takes them, before it
// is opened. On error every file it opened is closed again. sourceFiles[i] is
// the path sourceCode[i] was opened from.
func ProjectDirectoryParse[SourceFile validatedSourceFile](args []string, alsoSubdirs bool, sourceFileNew func(directoryText string, pathText string) (SourceFile, error)) (cxArgs []string, sourceFiles []SourceFile, sourceCode []*os.File, err error) {
	defer func() {
		if err != nil {
			for _, file := range sourceCode {
				file.Close()
			}
			cxArgs, sourceFiles, sourceCode = nil, nil, nil
		}
	}()
	skip := false // flag for skipping arg
	for _, arg := range args {
		// skip arg if skip flag is specified
		if skip {
			skip = false
			continue
		}

		// cli flags are either "--key=value" or "-key value"
		// we have to skip both cases
		// NOTE: assumes every flag without = takes a value, so a bool flag swallows the
		// next argument, which may be a source file. See #101.
		if len(arg) > 1 && arg[0] == '-' {
			if !strings.Contains(arg, "=") {
				skip = true
			}
			continue
		}

		// cli cx flags are prefixed with "++"
		if len(arg) > 2 && arg[:2] == "++" {
			cxArgs = append(cxArgs, arg)
			continue
		}

		arg = filepath.Clean(arg)
		fi, err := os.Stat(arg)
		if err != nil {
			return cxArgs, sourceFiles, sourceCode, fmt.Errorf("%s: source file or library not found: %w", arg, err)
		}

		var argumentSourceFiles []SourceFile
		switch mode := fi.Mode(); {
		case mode.IsDir():
			// Checking if we want to check all subdirectories.
			if alsoSubdirs {
				argumentSourceFiles, err = directoryTreeSourceFilesList(arg, sourceFileNew)
			} else {
				argumentSourceFiles, err = directorySourceFilesList(arg, sourceFileNew)
			}
			if err != nil {
				return cxArgs, sourceFiles, sourceCode, fmt.Errorf("%s: list source files: %w", arg, err)
			}
		case mode.IsRegular():
			sourceFile, err := sourceFileNew("", arg)
			if err != nil {
				return cxArgs, sourceFiles, sourceCode, fmt.Errorf("%s: source file path: %w", arg, err)
			}
			argumentSourceFiles = []SourceFile{sourceFile}
		default:
			return cxArgs, sourceFiles, sourceCode, fmt.Errorf("%s: not a regular file or directory", arg)
		}
		for _, sourceFile := range argumentSourceFiles {
			file, err := os.Open(sourceFile.Text())
			if err != nil {
				return cxArgs, sourceFiles, sourceCode, fmt.Errorf("%s: open source file: %w", sourceFile.Text(), err)
			}
			sourceFiles = append(sourceFiles, sourceFile)
			sourceCode = append(sourceCode, file)
		}
	}

	return cxArgs, sourceFiles, sourceCode, nil
}

// directoryTreeSourceFilesList returns the .cx files below root, in its
// subdirectories too, in lexical order.
func directoryTreeSourceFilesList[SourceFile validatedSourceFile](root string, sourceFileNew func(directoryText string, pathText string) (SourceFile, error)) ([]SourceFile, error) {
	var sourceFiles []SourceFile
	err := filepath.Walk(root, func(pathText string, entryStat os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if entryStat.IsDir() || filepath.Ext(pathText) != ".cx" {
			return nil
		}
		sourceFile, err := sourceFileNew(root, pathText)
		if err != nil {
			return fmt.Errorf("%s: source file path: %w", pathText, err)
		}
		sourceFiles = append(sourceFiles, sourceFile)
		return nil
	})
	return sourceFiles, err
}

// directorySourceFilesList returns the .cx files in root, in lexical order.
func directorySourceFilesList[SourceFile validatedSourceFile](root string, sourceFileNew func(directoryText string, pathText string) (SourceFile, error)) ([]SourceFile, error) {
	var sourceFiles []SourceFile
	entries, err := ioutil.ReadDir(root)
	if err != nil {
		return sourceFiles, err
	}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".cx" {
			continue
		}
		pathText := filepath.Join(root, entry.Name())
		sourceFile, err := sourceFileNew(root, pathText)
		if err != nil {
			return sourceFiles, fmt.Errorf("%s: source file path: %w", pathText, err)
		}
		sourceFiles = append(sourceFiles, sourceFile)
	}
	return sourceFiles, nil
}

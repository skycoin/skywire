package cx

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t0-cx-runtime-hostpath"
	llvm "github.com/skycoin/skycoin-cx/t3-cx-compiler-llvm"
)

// The linkers of --llvm-linker. clang compiles the module and the C runtime
// with the clang on the PATH. tinygo compiles them with the clang inside
// TinyGo and links them into a TinyGo program, which brings the C library,
// compiler-rt, startup code and linker script of a TinyGo target, see
// docs/Microcontrollers.md.
const (
	buildLlvmLinkerClang  = "clang"
	buildLlvmLinkerTinygo = "tinygo"
)

// buildLlvmLinkerCode is the linker of a build, chosen by
// buildLlvmLinkerChoose from --llvm-linker and the tools found.
type buildLlvmLinkerCode int32

const (
	buildLlvmLinkerCodeClang buildLlvmLinkerCode = iota
	buildLlvmLinkerCodeTinygo
)

// buildLlvmTinygoEnv names the tinygo cx build runs, tinygo when unset.
const buildLlvmTinygoEnv = "CX_TINYGO"

// buildLlvmTinygoFlagsEnv holds more flags for tinygo build, such as
// -serial=uart for an ESP32-C3 in QEMU.
const buildLlvmTinygoFlagsEnv = "CX_TINYGO_FLAGS"

// buildLlvmTinygoEntryName is the name of the emitted entry function in a
// TinyGo program, whose main calls it.
const buildLlvmTinygoEntryName = "cx_program_main"

// buildLlvmTinygo returns the tinygo cx build runs, or "" when there is none.
func buildLlvmTinygo() string {
	tinygo := os.Getenv(buildLlvmTinygoEnv)
	if tinygo == "" {
		tinygo = "tinygo"
	}
	path, err := exec.LookPath(tinygo)
	if err != nil {
		return ""
	}
	return path
}

// buildLlvmLinkerChoose returns the linker of a build, or a problem. A
// TinyGo target needs tinygo. Without --llvm-linker it is clang, or tinygo
// when there is no clang and there is a tinygo.
func buildLlvmLinkerChoose(options buildOptions) (buildLlvmLinkerCode, string) {
	linkerName := options.buildOptionsLlvmLinkerName
	switch {
	case linkerName != "" && linkerName != buildLlvmLinkerClang && linkerName != buildLlvmLinkerTinygo:
		return buildLlvmLinkerCodeClang, fmt.Sprintf("unknown --llvm-linker %q, want %s or %s", linkerName, buildLlvmLinkerClang, buildLlvmLinkerTinygo)
	case options.buildOptionsLlvmTinygoTarget != "" && linkerName == buildLlvmLinkerClang:
		return buildLlvmLinkerCodeClang, "--llvm-tinygo-target needs --llvm-linker=tinygo"
	case options.buildOptionsLlvmTinygoTarget != "", linkerName == buildLlvmLinkerTinygo:
		return buildLlvmLinkerCodeTinygo, ""
	case linkerName == buildLlvmLinkerClang:
		return buildLlvmLinkerCodeClang, ""
	case buildLlvmClang() == "" && buildLlvmTinygo() != "":
		return buildLlvmLinkerCodeTinygo, ""
	}
	return buildLlvmLinkerCodeClang, ""
}

// buildLlvmTinygoTarget is the code generation of a TinyGo target, from
// tinygo info -json.
type buildLlvmTinygoTarget struct {
	buildLlvmTinygoTargetTriple         string
	buildLlvmTinygoTargetCpu            string
	buildLlvmTinygoTargetFeatures       string
	buildLlvmTinygoTargetStackSizeBytes uint64
}

// buildLlvmTinygoTargetRead runs tinygo info -json for target, the host when
// it is empty. The three fields are plain strings, so they are cut from the
// text and encoding/json stays out of cx (skycoin-cx#509).
func buildLlvmTinygoTargetRead(tinygo string, target string) (buildLlvmTinygoTarget, error) {
	args := []string{"info", "-json"}
	if target != "" {
		args = append(args, "-target="+target)
	}
	var stderr bytes.Buffer
	command := exec.Command(tinygo, args...)
	command.Stderr = &stderr
	out, err := command.Output()
	if err != nil {
		return buildLlvmTinygoTarget{}, fmt.Errorf("%s info %s: %v: %s", tinygo, target, err, strings.TrimSpace(stderr.String()))
	}
	field := func(key string) string {
		marker := []byte(`"` + key + `": "`)
		start := bytes.Index(out, marker)
		if start < 0 {
			return ""
		}
		fieldValueBytes := out[start+len(marker):]
		if end := bytes.IndexByte(fieldValueBytes, '"'); end >= 0 {
			return string(fieldValueBytes[:end])
		}
		return ""
	}
	codeGeneration := buildLlvmTinygoTarget{
		buildLlvmTinygoTargetTriple:   field("llvm-target"),
		buildLlvmTinygoTargetCpu:      field("cpu"),
		buildLlvmTinygoTargetFeatures: field("features"),
	}
	codeGeneration.buildLlvmTinygoTargetStackSizeBytes = buildLlvmTinygoStackSizeParse(out)
	if codeGeneration.buildLlvmTinygoTargetTriple == "" {
		return codeGeneration, fmt.Errorf("%s info -json %s gives no llvm-target", tinygo, target)
	}
	if codeGeneration.buildLlvmTinygoTargetTriple == buildLlvmTinygoTripleWasi {
		version, err := exec.Command(tinygo, "version").Output()
		if err != nil {
			return codeGeneration, fmt.Errorf("%s version: %v", tinygo, err)
		}
		codeGeneration.buildLlvmTinygoTargetTriple = buildLlvmTinygoTripleClang(codeGeneration.buildLlvmTinygoTargetTriple, buildLlvmTinygoLlvmMajorParse(version))
	}
	return codeGeneration, nil
}

// The wasm triples of TinyGo. LLVM 22 deprecated the first for the second.
const (
	buildLlvmTinygoTripleWasi   = "wasm32-unknown-wasi"
	buildLlvmTinygoTripleWasip1 = "wasm32-unknown-wasip1"
)

// buildLlvmTinygoTripleClang returns triple as TinyGo passes it to clang for
// LLVM llvmMajor, as compileopts.LLVMTriple of tinygo-org/tinygo#6309 does.
func buildLlvmTinygoTripleClang(triple string, llvmMajor int) string {
	if triple == buildLlvmTinygoTripleWasi && llvmMajor >= 22 {
		return buildLlvmTinygoTripleWasip1
	}
	return triple
}

// buildLlvmTinygoLlvmMajorParse returns the LLVM major version in the output
// of tinygo version, or 0 when it has none.
func buildLlvmTinygoLlvmMajorParse(version []byte) int {
	marker := []byte("LLVM version ")
	start := bytes.Index(version, marker)
	if start < 0 {
		return 0
	}
	major := 0
	for _, digit := range version[start+len(marker):] {
		if digit < '0' || digit > '9' {
			break
		}
		major = major*10 + int(digit-'0')
	}
	return major
}

// buildLlvmTinygoMain is the Go side of the TinyGo program: main runs the
// emitted entry, and the runtime ends the process through os.Exit.
const buildLlvmTinygoMain = `package main

/*
#cgo CFLAGS: -DCX_RT_TINYGO -DCX_RT_STACK_SIZE=%d -O2 -w
#cgo LDFLAGS: %s
#include <stdint.h>
int32_t %s(int32_t, char **);
*/
import "C"

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"unsafe"
)

// input is made at the first read, so a program that reads nothing keeps
// the RAM of a microcontroller.
var input *bufio.Reader

//export cx_rt_tinygo_exit
func cx_rt_tinygo_exit(code int32) {
	os.Exit(int(code))
}

//export cx_rt_tinygo_float_append
func cx_rt_tinygo_float_append(v float64, format int32, precision int32, bits int32, out *byte, room int32) int32 {
	var text [400]byte
	return int32(copy(unsafe.Slice(out, room), strconv.AppendFloat(text[:0], v, byte(format), int(precision), int(bits))))
}

//export cx_rt_tinygo_arg_count
func cx_rt_tinygo_arg_count() int32 {
	return int32(len(os.Args) - 1)
}

//export cx_rt_tinygo_arg_read
func cx_rt_tinygo_arg_read(index int32, out *byte, room int32) int32 {
	if index < 0 || int(index) >= len(os.Args)-1 {
		return -1
	}
	return int32(copy(unsafe.Slice(out, room), strings.TrimPrefix(os.Args[index+1], "++")))
}

//export cx_rt_tinygo_input_line_read
func cx_rt_tinygo_input_line_read(out *byte, room int32) int32 {
	if input == nil {
		input = bufio.NewReader(os.Stdin)
	}
	buffer := unsafe.Slice(out, room)
	copied := 0
	read := false
	for {
		line, err := input.ReadSlice('\n')
		read = read || len(line) > 0
		for _, character := range line {
			if character != '\n' && character != '\r' && copied < len(buffer) {
				buffer[copied] = character
				copied++
			}
		}
		if err != bufio.ErrBufferFull {
			if err != nil && !read {
				return -1
			}
			return int32(copied)
		}
	}
}

func main() {
	os.Exit(int(C.%s(0, nil)))
}
`

// buildLlvmTinygoNative compiles the module at modulePath with the clang of
// TinyGo for target, the host when it is empty, and builds it with the C
// runtime into a TinyGo program at output. The extension of output picks
// the file format of an embedded target, as tinygo build does.
func buildLlvmTinygoNative(modulePath hostpath.BuiltProgramFile, output hostpath.BuiltProgramFile, target string, debug bool) int {
	tinygo := buildLlvmTinygo()
	if tinygo == "" {
		return buildFail(fmt.Sprintf("wrote %s but found no tinygo to build it into %s, install TinyGo or set %s", modulePath.Text(), output.Text(), buildLlvmTinygoEnv))
	}
	codeGeneration, err := buildLlvmTinygoTargetRead(tinygo, target)
	if err != nil {
		return buildFail(err.Error())
	}
	directory, err := buildLlvmTemporaryDirectoryMake("cx-tinygo-")
	if err != nil {
		return buildFail(err.Error())
	}
	defer func() {
		if err := os.RemoveAll(directory.Text()); err != nil {
			fmt.Fprintf(os.Stderr, "cx build: cannot remove %s: %v\n", directory.Text(), err)
		}
	}()
	programObjectPath := filepath.Join(directory.Text(), "program.o")
	args := []string{"clang", "-c", "-O2", "-w", "--target=" + codeGeneration.buildLlvmTinygoTargetTriple}
	if codeGeneration.buildLlvmTinygoTargetCpu != "" && codeGeneration.buildLlvmTinygoTargetCpu != "generic" {
		args = append(args, "-Xclang", "-target-cpu", "-Xclang", codeGeneration.buildLlvmTinygoTargetCpu)
	}
	for _, feature := range strings.Split(codeGeneration.buildLlvmTinygoTargetFeatures, ",") {
		if feature != "" {
			args = append(args, "-Xclang", "-target-feature", "-Xclang", feature)
		}
	}
	if debug {
		args = append(args, "-g")
	}
	args = append(args, "-o", programObjectPath, modulePath.Text())
	if err := buildLlvmTinygoRun(tinygo, hostpath.Path{}, args); err != nil {
		return buildFail(err.Error())
	}
	files := map[string][]byte{
		"go.mod":             []byte("module cxprogram\n\ngo 1.22\n"),
		"main.go":            []byte(fmt.Sprintf(buildLlvmTinygoMain, codeGeneration.buildLlvmTinygoTargetStackSizeBytes, programObjectPath, buildLlvmTinygoEntryName, buildLlvmTinygoEntryName)),
		llvm.RuntimeFileName: llvm.RuntimeC,
	}
	for fileName, content := range files {
		if err := os.WriteFile(filepath.Join(directory.Text(), fileName), content, 0o644); err != nil {
			return buildFail(err.Error())
		}
	}
	outputAbsoluteText, err := filepath.Abs(output.Text())
	if err != nil {
		return buildFail(err.Error())
	}
	args = []string{"build", "-o", outputAbsoluteText}
	if target != "" {
		args = append(args, "-target="+target)
	}
	// TinyGo keeps DWARF by default, which made fib for wasip1 1.34 MB instead
	// of 74 KB. CX_TINYGO_FLAGS comes after it, so -no-debug=false still wins.
	if !debug {
		args = append(args, "-no-debug")
	}
	args = append(args, buildLlvmTinygoSchedulerArgs(codeGeneration.buildLlvmTinygoTargetTriple)...)
	args = append(args, strings.Fields(os.Getenv(buildLlvmTinygoFlagsEnv))...)
	if err := buildLlvmTinygoRun(tinygo, directory, append(args, ".")); err != nil {
		return buildFail(err.Error())
	}
	return valuetypes.CXSuccess
}

// buildLlvmTinygoSchedulerArgs returns -scheduler=none for a wasm triple. The
// default asyncify scheduler rewrites every function that can reach
// cx_rt_stop, and a CX program starts no goroutine, see optimizations/0001.
// Boards keep their scheduler, as no board run is tested.
func buildLlvmTinygoSchedulerArgs(triple string) []string {
	if strings.HasPrefix(triple, "wasm") {
		return []string{"-scheduler=none"}
	}
	return nil
}

// buildLlvmTinygoRun runs tinygo with args in directory, the working
// directory when it is the zero value, its output on stderr. GOFLAGS and
// GOWORK of the caller would apply to the generated module, so they are
// cleared.
func buildLlvmTinygoRun(tinygo string, directory hostpath.Path, args []string) error {
	command := exec.Command(tinygo, args...)
	command.Dir = directory.Text()
	command.Env = append(os.Environ(), "GOFLAGS=", "GOWORK=off")
	command.Stdout, command.Stderr = os.Stderr, os.Stderr
	if err := command.Run(); err != nil {
		return fmt.Errorf("%s %s: %v", tinygo, args[0], err)
	}
	return nil
}

// buildLlvmTinygoStackSizeDefault is the stack of a TinyGo target whose
// tinygo info gives no default-stack-size, the size of the wasip1 target.
const buildLlvmTinygoStackSizeDefault = 65536

// buildLlvmTinygoStackSizeParse returns the default-stack-size number of
// tinygo info -json, which the stack guard of decision D143 takes 7/8 of.
func buildLlvmTinygoStackSizeParse(targetJsonText []byte) uint64 {
	marker := []byte(`"default-stack-size": `)
	start := bytes.Index(targetJsonText, marker)
	if start < 0 {
		return buildLlvmTinygoStackSizeDefault
	}
	stackSizeBytes := uint64(0)
	for _, digit := range targetJsonText[start+len(marker):] {
		if digit < '0' || digit > '9' {
			break
		}
		stackSizeBytes = stackSizeBytes*10 + uint64(digit-'0')
	}
	if stackSizeBytes == 0 {
		return buildLlvmTinygoStackSizeDefault
	}
	return stackSizeBytes
}

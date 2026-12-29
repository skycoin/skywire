package cx

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/skycoin/skycoin-cx/t0-cx-core-digest"
	"github.com/skycoin/skycoin-cx/t0-cx-core-output"
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-core-hostpath"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
	llvm "github.com/skycoin/skycoin-cx/t3-cx-compiler-llvm"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	vm "github.com/skycoin/skycoin-cx/t3-cx-runtime-vm"
	"github.com/skycoin/skycoin-cx/t4-cx-compiler-astbuild"
	"github.com/skycoin/skycoin-cx/t4-cx-runtime-printer"
	core "github.com/skycoin/skycoin-cx/t5-cx-library-core"
	"github.com/skycoin/skycoin-cx/t6-cx-command-programrun"
)

// The --target values of cx build. core appends the program to a core
// binary, llvm compiles its image to LLVM IR, decisions D8 and D9.
const (
	buildTargetCore = "core"
	buildTargetLlvm = "llvm"
)

// buildLlvmStops maps each stop of the emitted code to the vm stop it
// copies.
var buildLlvmStops = [llvm.StopCount]vm.Stop{
	llvm.StopDivideByZero:             vm.StopDivideByZero,
	llvm.StopStackOverflow:            vm.StopStackOverflow,
	llvm.StopIndexNegative:            vm.StopIndexNegative,
	llvm.StopAddressInvalid:           vm.StopAddressInvalid,
	llvm.StopIndexOutOfRange:          vm.StopIndexOutOfRange,
	llvm.StopCipherHashStateInvalid:   vm.StopCipherHashStateInvalid,
	llvm.StopCipherHashStateTableFull: vm.StopCipherHashStateTableFull,
	llvm.StopNetReplayRecordMismatch:  vm.StopNetReplayRecordMismatch,
}

// buildLlvmOptions gives the emitted code the exit codes and messages of vm.
func buildLlvmOptions() llvm.Options {
	options := llvm.Options{AssertCode: valuetypes.CXAssert}
	for stop, vmStop := range buildLlvmStops {
		code := vm.StopExitCodes[vmStop]
		options.StopCodes[stop] = code
		options.StopLines[stop] = llvm.StopLineText(ast.ErrorString(int(code))) + ", " + llvm.StopLineText(printer.VmStopDescription(vmStop))
	}
	return options
}

// buildLlvm compiles the parsed program to LLVM IR, decision D9. An output
// ending in .ll gets the IR alone. Any other output is a native executable,
// which clang compiles from the IR, written beside it with .ll in place of
// .exe, and the C runtime. A program outside the vm subset is refused with
// the message vm gives.
func buildLlvm(options buildOptions) int {
	prgrm := astbuild.AST
	core.LibrariesEnabledResolve(prgrm)
	prgrm.CxIrState.CxIrStateMngGrowBoundary(prgrm.ProgramStderrWriterOf())
	prgrm.CxIrState.StringPool.StringPoolFreeze()
	llvmOptions := buildLlvmOptions()
	llvmOptions.Debug = options.buildOptionsDebug
	llvmOptions.StackGuard = options.buildOptionsLlvmStackGuard
	if options.buildOptionsLlvmStackBytesText != "" {
		stackBytes, err := strconv.ParseUint(options.buildOptionsLlvmStackBytesText, 10, 64)
		if err != nil || stackBytes == 0 {
			return buildFail(fmt.Sprintf("--llvm-stack-bytes %q is not a positive number of bytes", options.buildOptionsLlvmStackBytesText))
		}
		llvmOptions.StackBytes = stackBytes
	}
	linker, problem := buildLlvmLinkerChoose(options)
	if problem != "" {
		return buildFail(problem)
	}
	tinygoLink := linker == buildLlvmLinkerCodeTinygo && !strings.HasSuffix(options.buildOptionsOutput.Text(), buildLlvmExtension)
	if tinygoLink {
		llvmOptions.EntryName = buildLlvmTinygoEntryName
	}
	image, _, outside := programrun.ExecutorLower(prgrm)
	if code := core.OperationRefused(prgrm); code != 0 {
		// The program is refused before it runs, as cx refuses it, so its
		// code needs no native form.
		llvmOptions.RefusalLine, llvmOptions.RefusalCode = core.OperationRefusalLine(prgrm, code), valuetypes.CXRuntimeLibraryDisabled
		image, outside = ir.Image{ImageEntryInit: ir.ImageFuncNone, ImageEntryMain: ir.ImageFuncNone}, ""
	}
	if outside != "" {
		fmt.Fprintf(os.Stderr, "cx build: cannot run on vm: %s\n", outside)
		return valuetypes.CXRuntimeNotImplemented
	}
	if tinygoLink && image.ImageOperationsEnabled.OpcodeSetLibraryAny(opcodetable.LibraryCodeNet) {
		return buildFail("the program uses the net library, which --llvm-linker=tinygo leaves out")
	}
	if buildLlvmOpcodeUsed(&image, ir.OpcodeCompiler) {
		return buildFail(buildLlvmCompilerRefusal)
	}
	if buildLlvmOpcodeUsed(&image, ir.OpcodeHostAbi) {
		return buildFail(buildLlvmHostAbiRefusal)
	}
	if buildLlvmOpcodeUsed(&image, ir.OpcodeCxir) {
		return buildFail(buildLlvmCxirRefusal)
	}
	if image.ImageHeapSizeBytes != 0 || buildLlvmOpcodeUsed(&image, ir.OpcodeStr) {
		return buildFail(buildLlvmHeapRefusal)
	}
	if buildLlvmOpcodeUsed(&image, ir.OpcodeHost) {
		return buildFail(buildLlvmHostRefusal)
	}
	if buildLlvmOpcodeUsed(&image, ir.OpcodeFloatMathGo) {
		return buildFail(buildLlvmFloatMathRefusal)
	}
	if llvmOptions.RefusalLine == "" {
		report, recursive := buildCallGraphReport(&image, options.buildOptionsDepthQuiet, options.buildOptionsRecursionRefuse)
		fmt.Fprint(os.Stderr, report)
		if recursive && options.buildOptionsRecursionRefuse {
			return valuetypes.CXCompilationError
		}
	}
	module, stats, err := llvm.Emit(&image, llvmOptions)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cx build: cannot build for llvm: %v\n", err)
		return valuetypes.CXRuntimeNotImplemented
	}
	if options.buildOptionsStats {
		buildLlvmStatsPrint(stats)
	}
	output := options.buildOptionsOutput
	if strings.HasSuffix(output.Text(), buildLlvmExtension) {
		if err := os.WriteFile(output.Text(), module, 0o644); err != nil {
			return buildFail(err.Error())
		}
		return valuetypes.CXSuccess
	}
	modulePath, err := hostpath.BuiltProgramFileNew(strings.TrimSuffix(output.Text(), ".exe") + buildLlvmExtension)
	if err != nil {
		return buildFail(fmt.Sprintf("the LLVM module beside -o %s: %v", output.Text(), err))
	}
	if err := os.WriteFile(modulePath.Text(), module, 0o644); err != nil {
		return buildFail(err.Error())
	}
	if tinygoLink {
		return buildLlvmTinygoNative(modulePath, output, options.buildOptionsLlvmTinygoTarget, options.buildOptionsDebug)
	}
	return buildLlvmNative(modulePath, output, options.buildOptionsDebug, buildLlvmOutputThread(image.ImageOutputMode))
}

// buildLlvmExtension ends the file name of LLVM IR.
const buildLlvmExtension = ".ll"

// buildLlvmClangEnv names the C compiler that compiles LLVM IR, clang when
// it is unset.
const buildLlvmClangEnv = "CX_CLANG"

// buildLlvmClang returns the clang cx build runs, or "" when there is none.
func buildLlvmClang() string {
	clang := os.Getenv(buildLlvmClangEnv)
	if clang == "" {
		clang = "clang"
	}
	path, err := exec.LookPath(clang)
	if err != nil {
		return ""
	}
	return path
}

// buildLlvmTemporaryDirectoryMake makes a directory for the files of one
// native build under the temporary directory of the system, named by
// pattern, and refuses one that is not a valid host path.
func buildLlvmTemporaryDirectoryMake(pattern string) (hostpath.Path, error) {
	directoryText, err := os.MkdirTemp("", pattern)
	if err != nil {
		return hostpath.Path{}, err
	}
	directory, err := hostpath.PathNew(directoryText)
	if err != nil {
		return hostpath.Path{}, errors.Join(fmt.Errorf("temporary directory: %w", err), os.RemoveAll(directoryText))
	}
	return directory, nil
}

// buildLlvmNative compiles the module at modulePath and links it with the
// C runtime into the executable output.
func buildLlvmNative(modulePath hostpath.BuiltProgramFile, output hostpath.BuiltProgramFile, debug bool, thread bool) int {
	clang := buildLlvmClang()
	if clang == "" {
		return buildFail(fmt.Sprintf("wrote %s but found no clang to compile it into %s, install clang or TinyGo, set %s or give an output ending in .ll", modulePath.Text(), output.Text(), buildLlvmClangEnv))
	}
	directory, err := buildLlvmTemporaryDirectoryMake("cx-llvm-")
	if err != nil {
		return buildFail(err.Error())
	}
	defer os.RemoveAll(directory.Text())
	var defines []string
	if thread && runtime.GOOS != "windows" {
		// The writing thread of thread mode, see runtime.c.txt. Windows
		// writes as instant mode.
		defines = append(defines, "-DCX_RT_OUTPUT_THREAD", "-pthread")
	}
	runtimePath, err := buildLlvmRuntime(clang, directory, defines)
	if err != nil {
		return buildFail(err.Error())
	}
	args := append([]string{"-O2", "-w", "-o", output.Text(), modulePath.Text(), runtimePath}, defines...)
	if debug {
		args = append(args, "-g")
	}
	if runtime.GOOS != "windows" {
		// The MSVC C library holds the math functions, elsewhere libm does.
		args = append(args, "-lm")
	} else {
		// Winsock holds the sockets of the net library.
		args = append(args, "-lws2_32")
	}
	command := exec.Command(clang, args...)
	command.Stdout, command.Stderr = os.Stderr, os.Stderr
	if err := command.Run(); err != nil {
		return buildFail(fmt.Sprintf("%s: %v", clang, err))
	}
	return valuetypes.CXSuccess
}

// buildLlvmStatsPrint lists each scalar opcode of the module by how it was
// emitted, inline or as a runtime call, then the totals.
func buildLlvmStatsPrint(stats llvm.Stats) {
	seen := map[ir.Opcode]bool{}
	for op := range stats.StatsInline {
		seen[op] = true
	}
	for op := range stats.StatsFallback {
		seen[op] = true
	}
	ops := make([]int, 0, len(seen))
	for op := range seen {
		ops = append(ops, int(op))
	}
	sort.Ints(ops)
	inline, fallback := 0, 0
	for _, op := range ops {
		o := ir.Opcode(op)
		inline += stats.StatsInline[o]
		fallback += stats.StatsFallback[o]
		fmt.Fprintf(os.Stderr, "llvm %s inline %d runtime %d\n", llvm.OpcodeName(o), stats.StatsInline[o], stats.StatsFallback[o])
	}
	fmt.Fprintf(os.Stderr, "llvm scalar inline %d runtime %d, other runtime calls %d, frame regions alloca %d memory %d\n",
		inline, fallback, stats.StatsRuntime, stats.StatsAlloca, stats.StatsShadow)
}

// buildLlvmRuntime returns the C runtime compiled by clang, an object kept in
// the user cache under the hash of the runtime and the path of clang, so
// only the first native build compiles it. Without a cache, or with one that
// is not a valid host path, it returns the C source written to directory,
// which clang then compiles with the module.
func buildLlvmRuntime(clang string, directory hostpath.Path, defines []string) (string, error) {
	source := filepath.Join(directory.Text(), llvm.RuntimeFileName)
	if err := os.WriteFile(source, llvm.RuntimeC, 0o644); err != nil {
		return "", err
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return source, nil
	}
	key := append([]byte(clang), 0)
	for _, define := range defines {
		key = append(append(key, define...), 0)
	}
	hash := digest.CxHashOfBytes(append(key, llvm.RuntimeC...))
	runtimeObjectPath, err := hostpath.PathNew(filepath.Join(cache, "cx", "llvm-runtime-"+hex.EncodeToString(hash[:8])+".o"))
	if err != nil {
		return source, nil
	}
	if _, err := os.Stat(runtimeObjectPath.Text()); err == nil {
		return runtimeObjectPath.Text(), nil
	}
	runtimeObjectDirectoryText := filepath.Dir(runtimeObjectPath.Text())
	if err := os.MkdirAll(runtimeObjectDirectoryText, 0o755); err != nil {
		return source, nil
	}
	// Each build compiles to its own file and renames it into place, so
	// parallel builds never read a half written object.
	partialFile, err := os.CreateTemp(runtimeObjectDirectoryText, "llvm-runtime-*.o")
	if err != nil {
		return source, nil
	}
	partial := partialFile.Name()
	partialFile.Close()
	command := exec.Command(clang, append(append([]string{"-O2", "-w", "-c"}, defines...), "-o", partial, source)...)
	command.Stdout, command.Stderr = os.Stderr, os.Stderr
	if err := command.Run(); err != nil {
		os.Remove(partial)
		return "", fmt.Errorf("%s: compiling the runtime: %v", clang, err)
	}
	if err := os.Rename(partial, runtimeObjectPath.Text()); err != nil {
		os.Remove(partial)
		return source, nil
	}
	return runtimeObjectPath.Text(), nil
}

// buildLlvmOutputThread reports whether mode writes the output from a
// second thread, which a native program starts (decision D142).
func buildLlvmOutputThread(mode output.Mode) bool {
	return mode == output.ModeThread
}

// buildLlvmCxirRefusal is why a program that calls sys/cxir has no native
// form: a native executable holds machine code, not an image to read, and
// has no vm to run one (decision D153).
const buildLlvmCxirRefusal = "the program uses the cxir library, which has no native form, run it with cx or build an image"

// buildLlvmHostAbiRefusal is why a program that calls sys/cx_host_abi has no
// native form yet: the C runtime has no ring and no host.
const buildLlvmHostAbiRefusal = "the program uses the cx-host-abi library, which has no native form yet, run it with cx"

// buildLlvmHeapRefusal is why a program that uses the heap has no native
// form yet: the C runtime has no heap, append, collector or len of a str.
const buildLlvmHeapRefusal = "the program uses the heap or a str operation, which have no native form yet, run it with cx"

// buildLlvmHostRefusal is why a program that reads the clock or calls os.Exit
// has no native program yet.
const buildLlvmHostRefusal = "the program reads the clock or calls os.Exit, which have no native form yet, run it with cx"

// buildLlvmFloatMathRefusal is why a program that calls float math such as
// f64.sin has no native form yet: the C library can differ from Go's math in
// the last bit, and every form of a program gives the same result.
const buildLlvmFloatMathRefusal = "the program uses float math such as sin or pow, whose C library result can differ from cx in the last bit, run it with cx"

// buildLlvmCompilerRefusal is why a program that calls sys/compiler has no
// native form: it runs the Go compiler of cx, which a native executable does
// not hold, and makes images that need vm (decision D152).
const buildLlvmCompilerRefusal = "the program uses the compiler library, which has no native form, run it with cx"

// buildLlvmOpcodeUsed reports whether image has an opcode of library, which
// reports whether an opcode is one of its own.
func buildLlvmOpcodeUsed(image *ir.Image, library func(ir.Opcode) bool) bool {
	for i := range image.ImageFuncs {
		for _, in := range image.ImageFuncs[i].FuncCode {
			if library(in.InstrOpcode) {
				return true
			}
		}
	}
	return false
}

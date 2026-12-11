package cx

import (
	"fmt"
	"strings"

	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-runtime-hostpath"
)

// buildOptions holds the flags of cx build. buildOptionsCompile are the
// arguments left for the compiler, the source files and the cx flags.
type buildOptions struct {
	buildOptionsOutput             hostpath.BuiltProgramFile
	buildOptionsCore               hostpath.Path
	buildOptionsHelp               bool
	buildOptionsTarget             buildTargetCode
	buildOptionsStats              bool
	buildOptionsDebug              bool
	buildOptionsDepthQuiet         bool
	buildOptionsLlvmLinkerName     string
	buildOptionsLlvmTinygoTarget   string
	buildOptionsLlvmStackBytesText string
	buildOptionsLlvmStackGuard     bool
	buildOptionsRecursionRefuse    bool
	buildOptionsCompile            []string
}

// buildOptionsParse splits args into the flags of cx build and the rest. It
// returns a problem with the arguments, or "".
func buildOptionsParse(args []string) (options buildOptions, problem string) {
	var outputText, coreText, targetText string
	for index := 0; index < len(args); index++ {
		arg := args[index]
		flagName, flagValueText, valueGiven := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if !strings.HasPrefix(arg, "-") {
			if arg == "help" {
				options.buildOptionsHelp = true
				continue
			}
			options.buildOptionsCompile = append(options.buildOptionsCompile, arg)
			continue
		}
		var target *string
		switch flagName {
		case "h", "help":
			options.buildOptionsHelp = true
			continue
		case "o", "output":
			target = &outputText
		case "core":
			target = &coreText
		case "llvm-linker":
			target = &options.buildOptionsLlvmLinkerName
		case "llvm-tinygo-target":
			target = &options.buildOptionsLlvmTinygoTarget
		case "llvm-stack-bytes":
			target = &options.buildOptionsLlvmStackBytesText
		case "target":
			target = &targetText
		case "llvm-stats":
			options.buildOptionsStats = true
			continue
		case "llvm-debug":
			options.buildOptionsDebug = true
			continue
		case "depth-quiet":
			options.buildOptionsDepthQuiet = true
			continue
		case "llvm-stack-guard":
			options.buildOptionsLlvmStackGuard = true
			continue
		case "recursion-refuse":
			options.buildOptionsRecursionRefuse = true
			continue
		default:
			options.buildOptionsCompile = append(options.buildOptionsCompile, arg)
			continue
		}
		if !valueGiven {
			if index+1 == len(args) {
				return options, fmt.Sprintf("flag %s needs a value", arg)
			}
			index++
			flagValueText = args[index]
		}
		*target = flagValueText
	}
	if outputText != "" {
		outputFile, err := hostpath.BuiltProgramFileNew(outputText)
		if err != nil {
			return options, fmt.Sprintf("-o %s: %v", outputText, err)
		}
		options.buildOptionsOutput = outputFile
	}
	if coreText != "" {
		corePath, err := hostpath.PathNew(coreText)
		if err != nil {
			return options, fmt.Sprintf("--core %s: %v", coreText, err)
		}
		options.buildOptionsCore = corePath
	}
	targetCode, found := buildTargetCodeFind(targetText)
	if !found {
		return options, fmt.Sprintf("unknown --target %q, want %s, %s or %s", targetText, buildTargetCore, buildTargetLlvm, buildTargetImage)
	}
	options.buildOptionsTarget = targetCode
	if options.buildOptionsLlvmStackBytesText != "" && !options.buildOptionsLlvmStackGuard {
		return options, "--llvm-stack-bytes needs --llvm-stack-guard"
	}
	if options.buildOptionsRecursionRefuse && options.buildOptionsTarget == buildTargetCodeCore {
		return options, "--recursion-refuse needs --target=llvm or image, which build the call graph"
	}
	return options, ""
}

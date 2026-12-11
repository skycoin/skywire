package cx

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
)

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

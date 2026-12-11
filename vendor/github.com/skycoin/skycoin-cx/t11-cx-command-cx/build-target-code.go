package cx

// buildTargetCode is a --target of cx build, read from its text by
// buildTargetCodeFind. The zero value is the default, core.
type buildTargetCode int32

const (
	buildTargetCodeCore buildTargetCode = iota
	buildTargetCodeLlvm
	buildTargetCodeImage
)

// buildTargetCodeFind returns the code of a --target text, core for "".
func buildTargetCodeFind(targetText string) (buildTargetCode, bool) {
	if targetText == "" {
		return buildTargetCodeCore, true
	}
	for code, text := range buildTargetTexts {
		if text == targetText {
			return buildTargetCode(code), true
		}
	}
	return buildTargetCodeCore, false
}

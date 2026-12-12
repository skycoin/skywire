package parsing

// compileTimeIfBuiltinCode is a built-in constant cx.<name> of a condition,
// see the Compile-time if section of LanguageGuide.md.
type compileTimeIfBuiltinCode int32

const (
	compileTimeIfBuiltinCodeOperatingSystem compileTimeIfBuiltinCode = iota
	compileTimeIfBuiltinCodeArchitecture
	compileTimeIfBuiltinCodeExecutor
	compileTimeIfBuiltinCodeHostIndependent
	compileTimeIfBuiltinCodeVersion
	compileTimeIfBuiltinCodeLibraryEnabled
	compileTimeIfBuiltinCodeCount
)

// compileTimeIfBuiltinCodeFind returns the built-in named builtinText.
func compileTimeIfBuiltinCodeFind(builtinText string) (compileTimeIfBuiltinCode, bool) {
	for code, text := range compileTimeIfBuiltinTexts {
		if text == builtinText {
			return compileTimeIfBuiltinCode(code), true
		}
	}
	return 0, false
}

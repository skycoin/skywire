package parsing

import (
	"strings"

	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// compileTimeIfConst is a package-level const a condition may read, with the
// tokens of its value after constDeclarationsExpand.
type compileTimeIfConst struct {
	constPackageName ast.CXNameText
	constFloat       bool
	constTokens      []constToken
	constVisited     bool
	constDone        bool
	constValue       compileTimeIfValue
	constProblem     string
}

// compileTimeIfConstSpecRead adds the names of one const spec to constants.
func compileTimeIfConstSpecRead(constants map[compileTimeIfConstKey]*compileTimeIfConst, packageName ast.CXNameText, spec []constToken) {
	var names []ast.CXNameText
	i := 0
	for i < len(spec) && constIdentifier(spec[i].constTokenText) {
		names = append(names, ast.CXNameText(spec[i].constTokenText))
		i++
		if i < len(spec) && spec[i].constTokenText == "," {
			i++
			continue
		}
		break
	}
	assign := i
	for assign < len(spec) && spec[assign].constTokenText != "=" {
		assign++
	}
	if assign == len(spec) {
		return
	}
	typeName := strings.TrimSpace(constTokensText(spec, i, assign))
	var values [][]constToken
	start, depth := assign+1, 0
	for j := assign + 1; j <= len(spec); j++ {
		if j < len(spec) {
			switch spec[j].constTokenText {
			case "(", "[", "{":
				depth++
				continue
			case ")", "]", "}":
				depth--
				continue
			}
			if depth != 0 || spec[j].constTokenText != "," {
				continue
			}
		}
		values = append(values, spec[start:j])
		start = j + 1
	}
	for index, constName := range names {
		if index < len(values) {
			constants[compileTimeIfConstKey{packageName, constName}] = &compileTimeIfConst{constPackageName: packageName, constFloat: typeName == "f32" || typeName == "f64", constTokens: values[index]}
		}
	}
}

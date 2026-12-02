package astbuild

import (
	"strings"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// ConstantsDeclarePassOne declares the globals of const a, b T = x, y in
// pass one. A const is a global that its initializer sets before main and
// that no statement assigns (skycoin-cx#683).
func ConstantsDeclarePassOne(prgrm *ast.CXProgram, names []*ast.CXArgument, spec *ast.CXArgument, passOneValues []GlobalValue) {
	constantsMark(prgrm, names)
	if passOneValues == nil {
		constantsDeclareInvalid(prgrm, names, spec)
		return
	}
	GlobalsDeclare(prgrm, names, spec, nil, passOneValues, true)
}

// ConstantsDeclare declares the globals of const a, b T = x, y in pass two,
// and refuses a const without a value or with a value that is not a constant
// expression of literals, other consts and operators, as Go does
// (https://go.dev/ref/spec#Constant_expressions).
func ConstantsDeclare(prgrm *ast.CXProgram, names []*ast.CXArgument, spec *ast.CXArgument, values [][]ast.CXExpression) {
	constantsMark(prgrm, names)
	if values == nil {
		file, line, column := ast.CXArgumentDebugPosition(prgrm, names[0].ArgDetails)
		prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeMessage, file, line, column, ast.CompileErrorOperands{prgrm.CXProgramCompileErrorText("missing init expr for const declaration")})
		constantsDeclareInvalid(prgrm, names, spec)
		return
	}
	for i, value := range values {
		if reason := constantValueRefusal(prgrm, value); reason != "" {
			name := names[min(i, len(names)-1)]
			file, line, column := ast.CXArgumentDebugPosition(prgrm, name.ArgDetails)
			prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeMessage, file, line, column, ast.CompileErrorOperands{prgrm.CXProgramCompileErrorText("the value of const " + prgrm.CXProgramNameText(name.Name) + " is not constant: " + reason)})
		}
	}
	GlobalsDeclare(prgrm, names, spec, values, nil, true)
}

// constantsMark records each name as a const of the current package.
func constantsMark(prgrm *ast.CXProgram, names []*ast.CXArgument) {
	pkg, err := prgrm.CurrentPackageGet()
	if err != nil {
		return
	}
	for _, name := range names {
		prgrm.CXProgramGlobalConstantAdd(ast.CXPackageIndex(pkg.Index), name.Name)
	}
}

// constantsDeclareInvalid declares the names of a const without a value, so
// their uses report nothing more.
func constantsDeclareInvalid(prgrm *ast.CXProgram, names []*ast.CXArgument, spec *ast.CXArgument) {
	if spec == nil {
		spec = DeclarationSpecifiersBasic(prgrm, valuetypes.INVALID)
	}
	GlobalsDeclare(prgrm, names, spec, nil, nil, false)
}

// constantOperators are the operators a constant expression may use, alone
// as the untyped operators or after a type as i32.add, with the conversions
// between the basic types.
var constantOperators = map[string]bool{
	"identity": true, "eq": true, "uneq": true, "lt": true, "gt": true, "lteq": true, "gteq": true,
	"bitand": true, "bitor": true, "bitxor": true, "bitclear": true, "bitshl": true, "bitshr": true,
	"mul": true, "div": true, "mod": true, "add": true, "sub": true, "neg": true, "bitnot": true,
	"and": true, "or": true, "not": true,
	"bool": true, "i8": true, "i16": true, "i32": true, "i64": true,
	"ui8": true, "ui16": true, "ui32": true, "ui64": true, "f32": true, "f64": true,
}

// constantValueRefusal returns why the expressions of a const value are not
// a constant expression, or "" when they are.
func constantValueRefusal(prgrm *ast.CXProgram, value []ast.CXExpression) string {
	for _, expr := range value {
		if expr.Type == ast.CXOperationTypeLine {
			continue
		}
		atomicOperator, err := prgrm.CXAtomicOpGet(expr.Index)
		if err != nil {
			continue
		}
		if operator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(atomicOperator.Callee); operator != nil {
			name := prgrm.CXProgramNameText(operator.Name)
			if !operator.BuiltIn() {
				return "it calls " + name
			}
			if code := operator.Opcode; code > 0 {
				if row, found := opcodetable.OpcodeLifecycleLiveByNumber(code); found {
					name = row.Name
				}
			}
			if !constantOperators[name[strings.LastIndexByte(name, '.')+1:]] {
				return "it calls " + name
			}
		}
		for _, input := range atomicOperator.InputsGet(prgrm) {
			if reason := constantInputRefusal(prgrm, atomicOperator, input); reason != "" {
				return reason
			}
		}
	}
	return ""
}

// constantInputRefusal returns why an input of a constant expression is not
// constant: a name that is no const, or a name whose address is taken.
func constantInputRefusal(prgrm *ast.CXProgram, atomicOperator *ast.CXAtomicOperator, input ast.CXTypeSignatureIndex) string {
	signature := prgrm.CXTypeSignatureFromArrayGet(input)
	name := StripNameNumber(prgrm, signature.Name)
	if name == 0 || TemporaryVariable(prgrm, name) {
		return ""
	}
	if !prgrm.CXProgramGlobalConstant(signature.Package, name) && !prgrm.CXProgramGlobalConstant(atomicOperator.Package, name) {
		return "it reads " + prgrm.CXProgramNameText(name)
	}
	return ""
}

// ConstantAssignmentRefusal records an error when the output of an
// expression of the function fn assigns a const, or an input takes its
// address. Only the initializers in the init function set a const.
func ConstantAssignmentRefusal(prgrm *ast.CXProgram, fn *ast.CXFunction, typeSignatureIdx ast.CXTypeSignatureIndex, output bool) {
	if fn.Name == prgrm.CxIrState.CxIrStateNameSysInit || len(prgrm.CxIrState.CxIrStateGlobalConstants) == 0 {
		return
	}
	signature := prgrm.CXTypeSignatureFromArrayGet(typeSignatureIdx)
	name := StripNameNumber(prgrm, signature.Name)
	if name == 0 || TemporaryVariable(prgrm, name) || fn.LocalVariableDeclared(name) || !prgrm.CXProgramGlobalConstant(signature.Package, name) {
		return
	}
	reference := signature.PassBy == opcodetable.PassByReference
	if signature.Type == ast.TypeCXArgumentDeprecate {
		reference = reference || prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(signature.Meta)).PassBy == opcodetable.PassByReference
	}
	reason := ""
	switch {
	case output:
		reason = "cannot assign to const "
	case reference:
		reason = "cannot take the address of const "
	default:
		return
	}
	file, line, column := ast.CXArgumentDebugPosition(prgrm, signature.ArgDetails)
	prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeMessage, file, line, column, ast.CompileErrorOperands{prgrm.CXProgramCompileErrorText(reason + prgrm.CXProgramNameText(name))})
}

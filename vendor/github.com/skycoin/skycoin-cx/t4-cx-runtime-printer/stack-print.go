package printer

import (
	"strconv"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// printerStackValueBadIndex is printed for a value whose index is out of range.
var printerStackValueBadIndex = []byte("<index out of range>")

// printerStackHeader starts the dump.
var printerStackHeader = []byte("\n===Callstack===\n")

// printerStackValueLine appends "\tfile:line : name() : value\n" for the
// value of argTypeSig in the frame at fp, at fileName and fileLine. A value
// whose index is bad, often the one that failed, prints as a placeholder.
func printerStackValueLine(dst []byte, prgrm *ast.CXProgram, fp valuetypes.Pointer, argTypeSig *ast.CXTypeSignature, variableName []byte, fileName []byte, fileLine int) []byte {
	dst = append(dst, '\t')
	dst = append(dst, fileName...)
	dst = append(dst, ':')
	dst = strconv.AppendInt(dst, int64(fileLine), 10)
	dst = append(dst, " : "...)
	dst = append(dst, variableName...)
	dst = append(dst, "() : "...)
	if offset, valid := ast.FinalOffsetChecked(prgrm, fp, argTypeSig); !valid || int(offset) >= len(prgrm.Memory) {
		dst = append(dst, printerStackValueBadIndex...)
	} else {
		dst = ast.PrintableValueAppend(dst, prgrm, fp, argTypeSig)
	}
	return append(dst, '\n')
}

// printerStackSameName reports whether a and b name the same variable of the
// same package.
func printerStackSameName(a, b *ast.CXTypeSignature) bool {
	return a.NameGid == b.NameGid && a.Package == b.Package
}

// printerStackShown reports whether the expression argument sig is printed,
// as an input when output is false.
func printerStackShown(sig *ast.CXTypeSignature, operator *ast.CXFunction, output bool) bool {
	if sig.NameGid == stringpool.StringGidNil || operator == nil {
		return false
	}
	if !output {
		return true
	}
	switch sig.Type {
	case ast.TypeCXArgumentDeprecate, ast.TypeAtomic, ast.TypePointerAtomic, ast.TypeArrayAtomic,
		ast.TypePointerArrayAtomic, ast.TypeSliceAtomic, ast.TypePointerSliceAtomic:
		return true
	}
	return false
}

// printerStackAtomicOp returns the atomic operator of expr and its function.
func printerStackAtomicOp(cxprogram *ast.CXProgram, expr *ast.CXExpression) (*ast.CXAtomicOperator, *ast.CXFunction) {
	// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
	// Now an arena getter, site S0469.
	cxAtomicOp, err := cxprogram.CXAtomicOpGet(expr.Index)
	if err != nil {
		cxprogram.RunInvariantErrorReport(err)
	}
	return cxAtomicOp, cxprogram.CxIrState.CxIrStateFunctionGetOrNil(cxAtomicOp.Callee)
}

// printerStackShownBefore reports whether a variable named as sig is an
// input or output of op, or was printed for an expression argument before
// argument index of expression exprIndex, its outputs following its inputs.
// The dump prints each variable once.
func printerStackShownBefore(cxprogram *ast.CXProgram, op *ast.CXFunction, sig *ast.CXTypeSignature, exprIndex, index int) bool {
	for _, params := range [2][]ast.CXTypeSignatureIndex{op.InputsGet(cxprogram), op.OutputsGet(cxprogram)} {
		for _, paramIdx := range params {
			if printerStackSameName(cxprogram.CXTypeSignatureFromArrayGet(paramIdx), sig) {
				return true
			}
		}
	}
	for e := 0; e <= exprIndex; e++ {
		if op.Expressions[e].Type == ast.CXOperationTypeLine {
			continue
		}
		cxAtomicOp, operator := printerStackAtomicOp(cxprogram, &op.Expressions[e])
		arg := 0
		for k, args := range [2][]ast.CXTypeSignatureIndex{cxAtomicOp.InputsGet(cxprogram), cxAtomicOp.OutputsGet(cxprogram)} {
			for _, argIdx := range args {
				if e == exprIndex && arg == index {
					return false
				}
				arg++
				other := cxprogram.CXTypeSignatureFromArrayGet(argIdx)
				if printerStackShown(other, operator, k == 1) && printerStackSameName(other, sig) {
					return true
				}
			}
		}
	}
	return false
}

// StackPrint prints the CX call stack of cxprogram from the current
// call down to the entry point, with the values of its arguments. Each frame
// is appended to the format buffer and written at once, so the debug opcode
// allocates nothing (#407).
func StackPrint(cxprogram *ast.CXProgram) {
	cxprogram.ProgramStdoutWriterOf().Write(printerStackHeader)

	// we're going backwards in the stack
	fp := cxprogram.Stack.Pointer

	for c := cxprogram.CallStackTop; c != valuetypes.InvalidPointer; c-- {
		op := cxprogram.CxIrState.CXFunctionMng.CXFunctionGet(cxprogram.CallStack[c].Function)
		fp -= op.FrameSizeBytes
		opName := cxprogram.CXProgramNameBytes(op.NameGid)

		text := cxprogram.ProgramFormatBuffer[:0]
		text = append(text, ">>> "...)
		text = append(text, opName...)
		text = append(text, "()\n"...)

		for k, params := range [2][]ast.CXTypeSignatureIndex{op.InputsGet(cxprogram), op.OutputsGet(cxprogram)} {
			for _, paramIdx := range params {
				// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
				// Now an arena getter, site S0465.
				param := cxprogram.CXTypeSignatureFromArrayGet(paramIdx)
				if k == 0 {
					text = append(text, "ProgramInput\n"...)
				} else {
					text = append(text, "ProgramOutput\n"...)
				}
				fileName, fileLine := ast.CXArgumentDebugFileLine(cxprogram, param.ArgDetails)
				text = printerStackValueLine(text, cxprogram, fp, param, opName, fileName, fileLine)
				// OBJMODEL: state.CXPackageMng.CXPackageGet(gid), phase 5 #362.
				// Now an arena getter, site S0466.
				if _, err := cxprogram.PackageFromArrayGet(param.Package); err != nil {
					cxprogram.RunInvariantErrorReport(err)
				}
			}
		}

		exprsStart := len(text)
		text = append(text, "Expressions\n "...)
		exprsShown := false
		// An expression's values print at the line of the expression, not at
		// the declaration of a callee's parameter, see #805.
		var exprFileName []byte
		exprFileLine := -1
		for e := range op.Expressions {
			if op.Expressions[e].Type == ast.CXOperationTypeLine {
				if cxLine, err := cxprogram.CXLineGet(op.Expressions[e].Index); err == nil {
					exprFileName, exprFileLine = cxprogram.CXProgramSourceFileBytes(cxLine.FileName), cxLine.LineSourceIndex
				}
				continue
			}
			cxAtomicOp, operator := printerStackAtomicOp(cxprogram, &op.Expressions[e])
			arg := 0
			for k, args := range [2][]ast.CXTypeSignatureIndex{cxAtomicOp.InputsGet(cxprogram), cxAtomicOp.OutputsGet(cxprogram)} {
				for _, argIdx := range args {
					index := arg
					arg++
					// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
					// Now an arena getter, site S0471.
					sig := cxprogram.CXTypeSignatureFromArrayGet(argIdx)
					if !printerStackShown(sig, operator, k == 1) {
						continue
					}
					// OBJMODEL: state.CXPackageMng.CXPackageGet(gid), phase 5 #362.
					// Now an arena getter, site S0472.
					if _, err := cxprogram.PackageFromArrayGet(sig.Package); err != nil {
						cxprogram.RunInvariantErrorReport(err)
					}
					if printerStackShownBefore(cxprogram, op, sig, e, index) {
						continue
					}
					fileName, fileLine := exprFileName, exprFileLine
					if fileLine < 0 {
						fileName, fileLine = ast.CXArgumentDebugFileLine(cxprogram, sig.ArgDetails)
					}
					text = printerStackValueLine(text, cxprogram, fp, sig, cxAtomicOp.OperatorNameBytesGet(cxprogram), fileName, fileLine)
					exprsShown = true
				}
			}
		}
		if exprsShown {
			text = append(text, '\n')
		} else {
			text = text[:exprsStart]
		}

		cxprogram.ProgramStdoutWriterOf().Write(text)
		cxprogram.ProgramFormatBuffer = text[:0]
	}
}

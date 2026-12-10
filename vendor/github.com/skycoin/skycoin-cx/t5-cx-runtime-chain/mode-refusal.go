package chain

import (
	"crypto/sha256"
	"maps"
	"math/rand/v2"
	"slices"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// modeOperationsHostDependent names the opcodes outside the libraries whose
// result can differ between hosts. Go computes these float functions with
// assembly on some hosts and in Go on others.
var modeOperationsHostDependent = map[opcodetable.CXBuiltinName]bool{
	"f32.pow": true, "f32.acos": true, "f32.cos": true, "f32.asin": true, "f32.sin": true, "f32.log": true, "f32.log2": true, "f32.log10": true,
	"f64.pow": true, "f64.acos": true, "f64.cos": true, "f64.asin": true, "f64.sin": true, "f64.log": true, "f64.log2": true, "f64.log10": true,
}

// modeRefusal returns why prgrm cannot run in chain mode, or nil. A chain
// program uses no system library, nothing of sys/os such as sys/time, no
// graphics and no float function that depends on the host. The checks run
// once on the program, as the loader checks libraries (decision D119). From
// spec version 2 no f32 or f64 is allowed at all (decision D194). The random
// library is allowed, as modeRandomSeed seeds it from the state.
func modeRefusal(prgrm *ast.CXProgram, spec Spec) *Refusal {
	for library, used := range prgrm.ProgramLibrariesUsed {
		if used && library != opcodetable.LibraryCodeRandom {
			return refusalNew(RefusalCodeOperation, "a chain program cannot call the library %s", opcodetable.LibraryNameOf(library))
		}
	}
	for index := 0; index < prgrm.CXProgramFunctionSlotCount(); index++ {
		fn := prgrm.CXProgramFunctionSlotLive(index)
		if fn == nil || fn.Opcode == 0 {
			continue
		}
		code := fn.Opcode
		if function := ast.ExtensionFunctionOf(code); function != nil {
			return refusalNew(RefusalCodeOperation, "a chain program cannot call the registered function %s", function.ExtensionFunctionName)
		}
		row, found := opcodetable.OpcodeLifecycleLiveByCode(code)
		operationName := row.BuiltinName
		if !found {
			operationName = "a deprecated opcode"
		}
		switch group := opcodetable.OpcodeSignatureOf(code).OpcodeSignatureGroup; {
		case opcodetable.OpcodeLibraryOf(code) == opcodetable.LibraryCodeRandom:
		case opcodetable.OpcodeLibraryOf(code) != 0:
			return refusalNew(RefusalCodeOperation, "a chain program cannot call %s of the library %s", operationName, opcodetable.LibraryNameOf(opcodetable.OpcodeLibraryOf(code)))
		case group != opcodetable.OpcodeGroupCore && group != opcodetable.OpcodeGroupRegexp:
			return refusalNew(RefusalCodeOperation, "a chain program cannot call %s, which reads the host", operationName)
		case modeOperationsHostDependent[operationName]:
			return refusalNew(RefusalCodeOperation, "a chain program cannot call %s, whose result depends on the host", operationName)
		}
	}
	if spec.SpecVersion >= SpecVersionFloatRefused {
		return modeFloatRefusal(prgrm)
	}
	return nil
}

// modeLibrariesClear enables no library for prgrm, so the image does not
// depend on the flags of cx. The seeded random library is not a host use,
// so it is not marked either, which keeps the state hashes of chains (#822).
func modeLibrariesClear(prgrm *ast.CXProgram) {
	prgrm.ProgramLibrariesEnabled = [opcodetable.LibraryCount]bool{}
	prgrm.ProgramOperationsEnabled = opcodetable.OpcodeSet{}
	prgrm.ProgramLibrariesUsed[opcodetable.LibraryCodeRandom] = false
}

// modeRandomSeed makes the rand opcodes of prgrm draw from ChaCha8 seeded
// with the hash of the state a step starts from, so every node draws the
// same numbers and the next step draws others.
func modeRandomSeed(prgrm *ast.CXProgram, previousHash [sha256.Size]byte) {
	prgrm.ProgramRandomSource = rand.NewChaCha8(previousHash)
}

// modeFloatRefusal returns a refusal naming the first f32 or f64 that prgrm
// declares or uses, or nil. It checks the globals and structs of every
// package, and the parameters, operands and operators of every function, so
// a literal, a declaration, a conversion and a float function are all found.
func modeFloatRefusal(prgrm *ast.CXProgram) *Refusal {
	for _, packageIndex := range slices.Sorted(maps.Values(prgrm.Packages)) {
		pkg, err := prgrm.PackageFromArrayGet(packageIndex)
		if err != nil {
			continue
		}
		if pkg.Globals != nil {
			for _, field := range pkg.Globals.Fields {
				if modeSignatureFloat(prgrm, field) {
					fieldName := prgrm.CXTypeSignatureFromArrayGet(field).NameGid
					if prgrm.CXProgramGlobalConstant(packageIndex, fieldName) {
						return modeFloatRefusalNew(modeDeclarationKindConst, prgrm.CXProgramNameText(pkg.NameGid)+"."+prgrm.CXProgramNameText(fieldName))
					}
					return modeFloatRefusalNew(modeDeclarationKindGlobal, prgrm.CXProgramNameText(pkg.NameGid)+"."+prgrm.CXProgramNameText(fieldName))
				}
			}
		}
		for _, structIndex := range slices.Sorted(maps.Values(pkg.Structs)) {
			strct := prgrm.StructFromArrayGet(structIndex)
			for _, field := range strct.Fields {
				if modeSignatureFloat(prgrm, field) {
					return modeFloatRefusalNew(modeDeclarationKindStruct, prgrm.CXProgramNameText(pkg.NameGid)+"."+prgrm.CXProgramNameText(strct.NameGid))
				}
			}
		}
	}
	for index := 0; index < prgrm.CXProgramFunctionSlotCount(); index++ {
		fn := prgrm.CXProgramFunctionSlotLive(index)
		if fn == nil || fn.BuiltIn() {
			continue
		}
		functionName := recursionFunctionName(prgrm, uint32(index))
		signatures := append(append([]ast.CXTypeSignatureIndex(nil), fn.InputsGet(prgrm)...), fn.OutputsGet(prgrm)...)
		for line := range fn.Expressions {
			expr := &fn.Expressions[line]
			if expr.Type == ast.CXOperationTypeLine {
				continue
			}
			atomicOperator, err := prgrm.CXAtomicOpGet(expr.Index)
			if err != nil {
				continue
			}
			signatures = append(append(signatures, atomicOperator.InputsGet(prgrm)...), atomicOperator.OutputsGet(prgrm)...)
			operator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(atomicOperator.Callee)
			if operator != nil && operator.BuiltIn() {
				signatures = append(append(signatures, operator.InputsGet(prgrm)...), operator.OutputsGet(prgrm)...)
			}
		}
		for _, signature := range signatures {
			if modeSignatureFloat(prgrm, signature) {
				return modeFloatRefusalNew(modeDeclarationKindFunction, functionName)
			}
		}
	}
	return nil
}

// modeSignatureFloat says whether the value signature names, or the field
// it reads, is of a type built on f32 or f64.
func modeSignatureFloat(prgrm *ast.CXProgram, signature ast.CXTypeSignatureIndex) bool {
	typeSignature := prgrm.CXTypeSignatureFromArrayGet(signature)
	if typeSignature.Type == ast.TypeStruct || typeSignature.Type == ast.TypePointerStruct {
		for _, field := range prgrm.CXTypeSignatureStructFromArrayGet(typeSignature.Meta).Fields {
			if modeArgumentFloat(prgrm.CXArgGet(field)) {
				return true
			}
		}
	}
	if typeSignature.Type == ast.TypeCXArgumentDeprecate {
		argument := prgrm.CXArgGet(ast.CXArgumentIndex(typeSignature.Meta))
		for _, field := range argument.Fields {
			if modeArgumentFloat(prgrm.CXArgGet(field)) {
				return true
			}
		}
		return modeArgumentFloat(argument)
	}
	_, code, _, _ := ast.SignatureGCDeclaration(prgrm, typeSignature)
	return code == valuetypes.F32 || code == valuetypes.F64
}

// modeArgumentFloat says whether argument is declared with a type built on
// f32 or f64.
func modeArgumentFloat(argument *ast.CXArgument) bool {
	_, code, _, _ := ast.CXArgumentGCDeclaration(argument)
	return code == valuetypes.F32 || code == valuetypes.F64
}

// modeDeclarationKindText is the kind of declaration a refusal of a float
// names.
type modeDeclarationKindText string

// The kinds of declaration modeFloatRefusal finds a float in.
const (
	modeDeclarationKindConst    modeDeclarationKindText = "the const"
	modeDeclarationKindGlobal   modeDeclarationKindText = "the global"
	modeDeclarationKindStruct   modeDeclarationKindText = "the struct"
	modeDeclarationKindFunction modeDeclarationKindText = "the function"
)

// modeFloatRefusalNew returns the refusal of a float found in the
// declaration of kind declarationKind named declarationName.
func modeFloatRefusalNew(declarationKind modeDeclarationKindText, declarationName ast.CXNameText) *Refusal {
	return refusalNew(RefusalCodeOperation, "a chain program of spec version %d cannot use f32 or f64, %s %s does", SpecVersionFloatRefused, declarationKind, declarationName)
}

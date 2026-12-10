package reflecttable

import "encoding/binary"

// Type is a type record as the compiler builds it.
type Type struct {
	TypeKind         int32
	TypeSizeBytes    int32
	TypeAlignment    int32
	TypeName         int32
	TypeElement      int32
	TypeElementCount int32
	TypeFields       []Field
	TypeMethods      []Method
	TypeFunction     int32
}

// Field is a field record, its name a member name number.
type Field struct {
	FieldName   int32
	FieldType   int32
	FieldOffset int32
}

// Method is a method record, its name a member name number.
type Method struct {
	MethodName     int32
	MethodFunction int32
}

// Function is a function record. FunctionName is -1 for a function type.
type Function struct {
	FunctionName    int32
	FunctionInputs  []int32
	FunctionOutputs []int32
}

// Builder collects the records of a table. The compiler fills it before the
// run, so nothing here runs in the run loop.
type Builder struct {
	BuilderTypes       []Type
	BuilderFunctions   []Function
	BuilderTypeNames   NamePool
	BuilderMemberNames NamePool
	// BuilderMetaRoom keeps room for the records the meta library adds at run
	// time, set when the program calls it (decision D151).
	BuilderMetaRoom bool
}

// CXReflectionName is the name of a CX type, field, method or function as
// the reflection table holds it.
type CXReflectionName string

// NamePool interns names in the order they are first seen.
type NamePool struct {
	NamePoolTexts   []CXReflectionName
	NamePoolNumbers map[CXReflectionName]int32
}

// NamePoolIntern returns the number of text, adding it when new.
func (pool *NamePool) NamePoolIntern(text CXReflectionName) int32 {
	if nameIndex, found := pool.NamePoolNumbers[text]; found {
		return nameIndex
	}
	if pool.NamePoolNumbers == nil {
		pool.NamePoolNumbers = map[CXReflectionName]int32{}
	}
	nameIndex := int32(len(pool.NamePoolTexts))
	pool.NamePoolTexts = append(pool.NamePoolTexts, text)
	pool.NamePoolNumbers[text] = nameIndex
	return nameIndex
}

// BuilderTypeAdd appends record and returns its type number.
func (builder *Builder) BuilderTypeAdd(record Type) int32 {
	builder.BuilderTypes = append(builder.BuilderTypes, record)
	return int32(len(builder.BuilderTypes) - 1)
}

// BuilderFunctionAdd appends record and returns its function number.
func (builder *Builder) BuilderFunctionAdd(record Function) int32 {
	builder.BuilderFunctions = append(builder.BuilderFunctions, record)
	return int32(len(builder.BuilderFunctions) - 1)
}

// BuilderEncode returns the table as the bytes every form reads. With
// BuilderMetaRoom each section keeps the room of MetaRoom after its records.
func (builder *Builder) BuilderEncode() []byte {
	room := MetaRoom{}
	if builder.BuilderMetaRoom {
		room = MetaRoomDefault
	}
	var fields []Field
	var methods []Method
	var parameters []int32
	types := make([]int32, 0, len(builder.BuilderTypes)*TypeWordCount)
	for _, record := range builder.BuilderTypes {
		types = append(types, record.TypeKind, record.TypeSizeBytes, record.TypeAlignment, record.TypeName,
			record.TypeElement, record.TypeElementCount, int32(len(fields)), int32(len(record.TypeFields)),
			int32(len(methods)), int32(len(record.TypeMethods)), record.TypeFunction)
		fields = append(fields, record.TypeFields...)
		methods = append(methods, record.TypeMethods...)
	}
	functions := make([]int32, 0, len(builder.BuilderFunctions)*FunctionWordCount)
	for _, record := range builder.BuilderFunctions {
		functions = append(functions, record.FunctionName, int32(len(record.FunctionInputs)), int32(len(record.FunctionOutputs)), int32(len(parameters)))
		parameters = append(parameters, record.FunctionInputs...)
		parameters = append(parameters, record.FunctionOutputs...)
	}

	var words []int32
	header := make([]int32, HeaderWordCount)
	section := func(headerWord int, values []int32, spare int) {
		header[headerWord] = int32(4 * (HeaderWordCount + len(words)))
		words = append(words, values...)
		words = append(words, make([]int32, spare)...)
	}
	header[HeaderTypeCount] = int32(len(builder.BuilderTypes))
	header[HeaderTypeCapacity] = int32(len(builder.BuilderTypes) + room.MetaRoomTypes)
	section(HeaderTypesOffset, types, room.MetaRoomTypes*TypeWordCount)
	fieldWords := make([]int32, 0, len(fields)*FieldWordCount)
	for _, field := range fields {
		fieldWords = append(fieldWords, field.FieldName, field.FieldType, field.FieldOffset)
	}
	header[HeaderFieldCount] = int32(len(fields))
	header[HeaderFieldCapacity] = int32(len(fields) + room.MetaRoomFields)
	section(HeaderFieldsOffset, fieldWords, room.MetaRoomFields*FieldWordCount)
	methodWords := make([]int32, 0, len(methods)*MethodWordCount)
	for _, method := range methods {
		methodWords = append(methodWords, method.MethodName, method.MethodFunction)
	}
	header[HeaderMethodCount] = int32(len(methods))
	header[HeaderMethodCapacity] = int32(len(methods) + room.MetaRoomMethods)
	section(HeaderMethodsOffset, methodWords, room.MetaRoomMethods*MethodWordCount)
	header[HeaderFunctionCount] = int32(len(builder.BuilderFunctions))
	header[HeaderFunctionCapacity] = int32(len(builder.BuilderFunctions) + room.MetaRoomFunctions)
	section(HeaderFunctionsOffset, functions, room.MetaRoomFunctions*FunctionWordCount)
	header[HeaderParameterCount] = int32(len(parameters))
	header[HeaderParameterCapacity] = int32(len(parameters) + room.MetaRoomParameters)
	section(HeaderParametersOffset, parameters, room.MetaRoomParameters)

	var nameSectionBytes []byte
	entries := func(pool *NamePool) []int32 {
		values := make([]int32, 0, len(pool.NamePoolTexts)*NameWordCount)
		for _, text := range pool.NamePoolTexts {
			values = append(values, int32(len(nameSectionBytes)), int32(len(text)))
			nameSectionBytes = append(nameSectionBytes, text...)
		}
		return values
	}
	header[HeaderTypeNameCount] = int32(len(builder.BuilderTypeNames.NamePoolTexts))
	header[HeaderTypeNameCapacity] = header[HeaderTypeNameCount] + int32(room.MetaRoomTypeNames)
	section(HeaderTypeNamesOffset, entries(&builder.BuilderTypeNames), room.MetaRoomTypeNames*NameWordCount)
	header[HeaderMemberNameCount] = int32(len(builder.BuilderMemberNames.NamePoolTexts))
	header[HeaderMemberNameCapacity] = header[HeaderMemberNameCount] + int32(room.MetaRoomMemberNames)
	section(HeaderMemberNamesOffset, entries(&builder.BuilderMemberNames), room.MetaRoomMemberNames*NameWordCount)
	header[HeaderPackageCapacity] = int32(room.MetaRoomPackages)
	section(HeaderPackagesOffset, nil, room.MetaRoomPackages*PackageWordCount)
	header[HeaderNameBytesOffset] = int32(4 * (HeaderWordCount + len(words)))
	header[HeaderNameByteCount] = int32(len(nameSectionBytes))
	header[HeaderNameByteCapacity] = int32(len(nameSectionBytes) + room.MetaRoomNameBytes)
	header[HeaderStructOpen], header[HeaderFunctionOpen], header[HeaderPackageOpen] = -1, -1, -1

	table := make([]byte, 0, 4*(HeaderWordCount+len(words))+len(nameSectionBytes)+room.MetaRoomNameBytes)
	for _, headerWord := range header {
		table = binary.LittleEndian.AppendUint32(table, uint32(headerWord))
	}
	for _, tableWord := range words {
		table = binary.LittleEndian.AppendUint32(table, uint32(tableWord))
	}
	table = append(table, nameSectionBytes...)
	return append(table, make([]byte, room.MetaRoomNameBytes)...)
}

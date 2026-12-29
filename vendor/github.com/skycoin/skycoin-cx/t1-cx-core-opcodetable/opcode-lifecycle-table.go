package opcodetable

// Opcode numbering conventions, see docs/Conventions.md.
//
// Every opcode has a fixed number, listed below in number order. The number is
// stored in serialized programs, so it never depends on registration order or
// build tags, and an opcode keeps it for life. A new opcode takes the next
// number after the highest in the table.
//
// A deleted opcode is deprecated, not removed. Its row stays with the version
// it was deprecated in, nothing registers a handler on its number, and the gap
// it leaves is never filled before its reassignable version. Reassigning a
// number adds a new row with the same number after the deprecated one.
//
// A renamed opcode keeps its number and its row, which takes the new name.
// OpcodeRenameTable records the old name and the version of the rename, the
// old name can no longer be called, and it is never given to another opcode.
//
// Columns are number, name, version added, version deprecated and version
// reassignable. A live opcode has 0 in the last two. An opcode older than
// language versioning has version added 0.
//
// A version is the integer yymmddnnnn, the release date and a release number
// on that day, for example 2611200001 is 2026-11-20 release 0001. Reassignable
// is the deprecated version plus OpcodeReassignmentIntervalYears years, same
// month and day, release 0001, so 2611200001 becomes 2711200001. A 29 February
// deprecation becomes reassignable on 1 March. LanguageVersionReassignable
// computes it, and opcode-history-language-version.go lists every lifecycle event in order.
//
// docs/opcodes.csv holds the same table, with the renames of each row in a
// former_names column as old@version separated by semicolons.
// TestFunctionalOpcodeLifecycleTableMatchesCSV fails when they differ, and
// CX_UPDATE_OPCODES_CSV=1 rewrites the CSV.
//
// Numbers 19 to 38, 45 to 72 and 86 to 126 sit inside the operator range
// markers below and were never assigned. An untyped operator must sit in that
// range, so a new one takes the lowest free number after its group, as bitnot
// took 85.

// OpcodeLifecycleTable is every opcode number ever assigned. Read only.
var OpcodeLifecycleTable = [...]OpcodeLifecycle{
	// number, name, version added, version deprecated, version reassignable
	{1, "identity", 0, 0, 0},
	{2, "jmp", 0, 0, 0},
	{3, "absjmp", 0, 0, 0},
	{4, "jmpeq", 0, 0, 0},
	{5, "jmpuneq", 0, 0, 0},
	{6, "jmpgt", 0, 0, 0},
	{7, "jmpgteq", 0, 0, 0},
	{8, "jmplt", 0, 0, 0},
	{9, "jmplteq", 0, 0, 0},
	{10, "jmpzero", 0, 0, 0},
	{11, "jmpnotzero", 0, 0, 0},
	{12, "nop", 0, 0, 0},
	{13, "goto", 0, 0, 0},
	{14, "break", 0, 0, 0},
	{15, "continue", 0, 0, 0},
	{16, "debug", 0, 0, 0},
	{17, "serialize", 0, 0, 0},
	{18, "deserialize", 0, 0, 0},
	{39, "eq", 0, 0, 0},
	{40, "uneq", 0, 0, 0},
	{41, "lt", 0, 0, 0},
	{42, "gt", 0, 0, 0},
	{43, "lteq", 0, 0, 0},
	{44, "gteq", 0, 0, 0},
	{73, "bitand", 0, 0, 0},
	{74, "bitor", 0, 0, 0},
	{75, "bitxor", 0, 0, 0},
	{76, "bitclear", 0, 0, 0},
	{77, "bitshl", 0, 0, 0},
	{78, "bitshr", 0, 0, 0},
	{79, "mul", 0, 0, 0},
	{80, "div", 0, 0, 0},
	{81, "mod", 0, 0, 0},
	{82, "add", 0, 0, 0},
	{83, "sub", 0, 0, 0},
	{84, "neg", 0, 0, 0},
	{85, "bitnot", 2611300002, 0, 0},
	{127, "assert", 0, 0, 0},
	{128, "test", 0, 0, 0},
	{129, "panic", 0, 0, 0},
	{130, "append", 0, 0, 0},
	{131, "bool.or", 0, 0, 0},
	{132, "bool.and", 0, 0, 0},
	{133, "bool.not", 0, 0, 0},
	{134, "cipher.GenerateKeyPair", 0, 2611240003, 2711240001},
	{135, "time.Sleep", 0, 0, 0},
	{136, "time.UnixMilli", 0, 0, 0},
	{137, "time.UnixNano", 0, 0, 0},
	{138, "os.GetWorkingDirectory", 0, 2611230001, 2711230001},
	{139, "os.LogFile", 0, 2611230001, 2711230001},
	{140, "os.Open", 0, 2611230001, 2711230001},
	{141, "os.Create", 0, 2611230001, 2711230001},
	{142, "os.Close", 0, 2611230001, 2711230001},
	{143, "os.Seek", 0, 2611230001, 2711230001},
	{144, "os.ReadStr", 0, 2611230001, 2711230001},
	{145, "os.ReadF64", 0, 2611230001, 2711230001},
	{146, "os.ReadF32", 0, 2611230001, 2711230001},
	{147, "os.ReadUI64", 0, 2611230001, 2711230001},
	{148, "os.ReadUI32", 0, 2611230001, 2711230001},
	{149, "os.ReadUI16", 0, 2611230001, 2711230001},
	{150, "os.ReadUI8", 0, 2611230001, 2711230001},
	{151, "os.ReadI64", 0, 2611230001, 2711230001},
	{152, "os.ReadI32", 0, 2611230001, 2711230001},
	{153, "os.ReadI16", 0, 2611230001, 2711230001},
	{154, "os.ReadI8", 0, 2611230001, 2711230001},
	{155, "os.ReadBOOL", 0, 2611230001, 2711230001},
	{156, "os.ReadF64Slice", 0, 2611230001, 2711230001},
	{157, "os.ReadF32Slice", 0, 2611230001, 2711230001},
	{158, "os.ReadUI64Slice", 0, 2611230001, 2711230001},
	{159, "os.ReadUI32Slice", 0, 2611230001, 2711230001},
	{160, "os.ReadUI16Slice", 0, 2611230001, 2711230001},
	{161, "os.ReadUI8Slice", 0, 2611230001, 2711230001},
	{162, "os.ReadI64Slice", 0, 2611230001, 2711230001},
	{163, "os.ReadI32Slice", 0, 2611230001, 2711230001},
	{164, "os.ReadI16Slice", 0, 2611230001, 2711230001},
	{165, "os.ReadI8Slice", 0, 2611230001, 2711230001},
	{166, "os.ReadAllText", 0, 2611230001, 2711230001},
	{167, "os.WriteStr", 0, 2611230001, 2711230001},
	{168, "os.WriteF64", 0, 2611230001, 2711230001},
	{169, "os.WriteF32", 0, 2611230001, 2711230001},
	{170, "os.WriteUI64", 0, 2611230001, 2711230001},
	{171, "os.WriteUI32", 0, 2611230001, 2711230001},
	{172, "os.WriteUI16", 0, 2611230001, 2711230001},
	{173, "os.WriteUI8", 0, 2611230001, 2711230001},
	{174, "os.WriteI64", 0, 2611230001, 2711230001},
	{175, "os.WriteI32", 0, 2611230001, 2711230001},
	{176, "os.WriteI16", 0, 2611230001, 2711230001},
	{177, "os.WriteI8", 0, 2611230001, 2711230001},
	{178, "os.WriteBOOL", 0, 2611230001, 2711230001},
	{179, "os.WriteF64Slice", 0, 2611230001, 2711230001},
	{180, "os.WriteF32Slice", 0, 2611230001, 2711230001},
	{181, "os.WriteUI64Slice", 0, 2611230001, 2711230001},
	{182, "os.WriteUI32Slice", 0, 2611230001, 2711230001},
	{183, "os.WriteUI16Slice", 0, 2611230001, 2711230001},
	{184, "os.WriteUI8Slice", 0, 2611230001, 2711230001},
	{185, "os.WriteI64Slice", 0, 2611230001, 2711230001},
	{186, "os.WriteI32Slice", 0, 2611230001, 2711230001},
	{187, "os.WriteI16Slice", 0, 2611230001, 2711230001},
	{188, "os.WriteI8Slice", 0, 2611230001, 2711230001},
	{189, "os.Run", 0, 2611230001, 2711230001},
	{190, "os.Exit", 0, 0, 0},
	{191, "json.Open", 0, 2611230001, 2711230001},
	{192, "json.Close", 0, 2611230001, 2711230001},
	{193, "json.More", 0, 2611230001, 2711230001},
	{194, "json.Next", 0, 2611230001, 2711230001},
	{195, "json.Type", 0, 2611230001, 2711230001},
	{196, "json.Delim", 0, 2611230001, 2711230001},
	{197, "json.Bool", 0, 2611230001, 2711230001},
	{198, "json.Float64", 0, 2611230001, 2711230001},
	{199, "json.Int64", 0, 2611230001, 2711230001},
	{200, "json.Str", 0, 2611230001, 2711230001},
	{201, "StartCPUProfile", 0, 2611230001, 2711230001},
	{202, "StopCPUProfile", 0, 2611230001, 2711230001},
	{203, "regexp.Compile", 0, 0, 0},
	{204, "regexp.MustCompile", 0, 0, 0},
	{205, "regexp.Regexp.Find", 0, 0, 0},
	{206, "tcp.Dial", 0, 2611230001, 2711230001},
	{207, "tcp.Listen", 0, 2611230001, 2711230001},
	{208, "tcp.Accept", 0, 2611230001, 2711230001},
	{209, "tcp.Close", 0, 2611230001, 2711230001},
	{210, "resize", 0, 0, 0},
	{211, "insert", 0, 0, 0},
	{212, "remove", 0, 0, 0},
	{213, "copy", 0, 0, 0},
	{214, "len", 0, 0, 0},
	{215, "printf", 0, 0, 0},
	{216, "sprintf", 0, 0, 0},
	{217, "read", 0, 0, 0},
	{218, "bool.eq", 0, 0, 0},
	{219, "bool.uneq", 0, 0, 0},
	{220, "bool.print", 0, 0, 0},
	{221, "i8.str", 0, 0, 0},
	{222, "i8.i16", 0, 0, 0},
	{223, "i8.i32", 0, 0, 0},
	{224, "i8.i64", 0, 0, 0},
	{225, "i8.ui8", 0, 0, 0},
	{226, "i8.ui16", 0, 0, 0},
	{227, "i8.ui32", 0, 0, 0},
	{228, "i8.ui64", 0, 0, 0},
	{229, "i8.f32", 0, 0, 0},
	{230, "i8.f64", 0, 0, 0},
	{231, "i16.str", 0, 0, 0},
	{232, "i16.i8", 0, 0, 0},
	{233, "i16.i32", 0, 0, 0},
	{234, "i16.i64", 0, 0, 0},
	{235, "i16.ui8", 0, 0, 0},
	{236, "i16.ui16", 0, 0, 0},
	{237, "i16.ui32", 0, 0, 0},
	{238, "i16.ui64", 0, 0, 0},
	{239, "i16.f32", 0, 0, 0},
	{240, "i16.f64", 0, 0, 0},
	{241, "i32.str", 0, 0, 0},
	{242, "i32.i8", 0, 0, 0},
	{243, "i32.i16", 0, 0, 0},
	{244, "i32.i64", 0, 0, 0},
	{245, "i32.ui8", 0, 0, 0},
	{246, "i32.ui16", 0, 0, 0},
	{247, "i32.ui32", 0, 0, 0},
	{248, "i32.ui64", 0, 0, 0},
	{249, "i32.f32", 0, 0, 0},
	{250, "i32.f64", 0, 0, 0},
	{251, "i64.str", 0, 0, 0},
	{252, "i64.i8", 0, 0, 0},
	{253, "i64.i16", 0, 0, 0},
	{254, "i64.i32", 0, 0, 0},
	{255, "i64.ui8", 0, 0, 0},
	{256, "i64.ui16", 0, 0, 0},
	{257, "i64.ui32", 0, 0, 0},
	{258, "i64.ui64", 0, 0, 0},
	{259, "i64.f32", 0, 0, 0},
	{260, "i64.f64", 0, 0, 0},
	{261, "ui8.str", 0, 0, 0},
	{262, "ui8.i8", 0, 0, 0},
	{263, "ui8.i16", 0, 0, 0},
	{264, "ui8.i32", 0, 0, 0},
	{265, "ui8.i64", 0, 0, 0},
	{266, "ui8.ui16", 0, 0, 0},
	{267, "ui8.ui32", 0, 0, 0},
	{268, "ui8.ui64", 0, 0, 0},
	{269, "ui8.f32", 0, 0, 0},
	{270, "ui8.f64", 0, 0, 0},
	{271, "ui16.str", 0, 0, 0},
	{272, "ui16.i8", 0, 0, 0},
	{273, "ui16.i16", 0, 0, 0},
	{274, "ui16.i32", 0, 0, 0},
	{275, "ui16.i64", 0, 0, 0},
	{276, "ui16.ui8", 0, 0, 0},
	{277, "ui16.ui32", 0, 0, 0},
	{278, "ui16.ui64", 0, 0, 0},
	{279, "ui16.f32", 0, 0, 0},
	{280, "ui16.f64", 0, 0, 0},
	{281, "ui32.str", 0, 0, 0},
	{282, "ui32.i8", 0, 0, 0},
	{283, "ui32.i16", 0, 0, 0},
	{284, "ui32.i32", 0, 0, 0},
	{285, "ui32.i64", 0, 0, 0},
	{286, "ui32.ui8", 0, 0, 0},
	{287, "ui32.ui16", 0, 0, 0},
	{288, "ui32.ui64", 0, 0, 0},
	{289, "ui32.f32", 0, 0, 0},
	{290, "ui32.f64", 0, 0, 0},
	{291, "ui64.str", 0, 0, 0},
	{292, "ui64.i8", 0, 0, 0},
	{293, "ui64.i16", 0, 0, 0},
	{294, "ui64.i32", 0, 0, 0},
	{295, "ui64.i64", 0, 0, 0},
	{296, "ui64.ui8", 0, 0, 0},
	{297, "ui64.ui16", 0, 0, 0},
	{298, "ui64.ui32", 0, 0, 0},
	{299, "ui64.f32", 0, 0, 0},
	{300, "ui64.f64", 0, 0, 0},
	{301, "f32.str", 0, 0, 0},
	{302, "f32.i8", 0, 0, 0},
	{303, "f32.i16", 0, 0, 0},
	{304, "f32.i32", 0, 0, 0},
	{305, "f32.i64", 0, 0, 0},
	{306, "f32.ui8", 0, 0, 0},
	{307, "f32.ui16", 0, 0, 0},
	{308, "f32.ui32", 0, 0, 0},
	{309, "f32.ui64", 0, 0, 0},
	{310, "f32.f64", 0, 0, 0},
	{311, "f64.str", 0, 0, 0},
	{312, "f64.i8", 0, 0, 0},
	{313, "f64.i16", 0, 0, 0},
	{314, "f64.i32", 0, 0, 0},
	{315, "f64.i64", 0, 0, 0},
	{316, "f64.ui8", 0, 0, 0},
	{317, "f64.ui16", 0, 0, 0},
	{318, "f64.ui32", 0, 0, 0},
	{319, "f64.ui64", 0, 0, 0},
	{320, "f64.f32", 0, 0, 0},
	{321, "i8.eq", 0, 0, 0},
	{322, "i8.uneq", 0, 0, 0},
	{323, "i8.bitand", 0, 0, 0},
	{324, "i8.bitor", 0, 0, 0},
	{325, "i8.bitxor", 0, 0, 0},
	{326, "i8.bitclear", 0, 0, 0},
	{327, "i8.bitshl", 0, 0, 0},
	{328, "i8.bitshr", 0, 0, 0},
	{329, "i8.add", 0, 0, 0},
	{330, "i8.sub", 0, 0, 0},
	{331, "i8.neg", 0, 0, 0},
	{332, "i8.mul", 0, 0, 0},
	{333, "i8.div", 0, 0, 0},
	{334, "i8.mod", 0, 0, 0},
	{335, "i8.gt", 0, 0, 0},
	{336, "i8.gteq", 0, 0, 0},
	{337, "i8.lt", 0, 0, 0},
	{338, "i8.lteq", 0, 0, 0},
	{339, "i8.print", 0, 0, 0},
	{340, "i8.abs", 0, 0, 0},
	{341, "i8.max", 0, 0, 0},
	{342, "i8.min", 0, 0, 0},
	{343, "i8.rand", 0, 0, 0},
	{344, "i16.eq", 0, 0, 0},
	{345, "i16.uneq", 0, 0, 0},
	{346, "i16.bitand", 0, 0, 0},
	{347, "i16.bitor", 0, 0, 0},
	{348, "i16.bitxor", 0, 0, 0},
	{349, "i16.bitclear", 0, 0, 0},
	{350, "i16.bitshl", 0, 0, 0},
	{351, "i16.bitshr", 0, 0, 0},
	{352, "i16.add", 0, 0, 0},
	{353, "i16.sub", 0, 0, 0},
	{354, "i16.neg", 0, 0, 0},
	{355, "i16.mul", 0, 0, 0},
	{356, "i16.div", 0, 0, 0},
	{357, "i16.mod", 0, 0, 0},
	{358, "i16.gt", 0, 0, 0},
	{359, "i16.gteq", 0, 0, 0},
	{360, "i16.lt", 0, 0, 0},
	{361, "i16.lteq", 0, 0, 0},
	{362, "i16.print", 0, 0, 0},
	{363, "i16.abs", 0, 0, 0},
	{364, "i16.max", 0, 0, 0},
	{365, "i16.min", 0, 0, 0},
	{366, "i16.rand", 0, 0, 0},
	{367, "i32.jmpeq", 0, 0, 0},
	{368, "i32.jmpuneq", 0, 0, 0},
	{369, "i32.jmpgt", 0, 0, 0},
	{370, "i32.jmpgteq", 0, 0, 0},
	{371, "i32.jmplt", 0, 0, 0},
	{372, "i32.jmplteq", 0, 0, 0},
	{373, "i32.jmpzero", 0, 0, 0},
	{374, "i32.jmpnotzero", 0, 0, 0},
	{375, "i32.eq", 0, 0, 0},
	{376, "i32.uneq", 0, 0, 0},
	{377, "i32.bitand", 0, 0, 0},
	{378, "i32.bitor", 0, 0, 0},
	{379, "i32.bitxor", 0, 0, 0},
	{380, "i32.bitclear", 0, 0, 0},
	{381, "i32.bitshl", 0, 0, 0},
	{382, "i32.bitshr", 0, 0, 0},
	{383, "i32.add", 0, 0, 0},
	{384, "i32.sub", 0, 0, 0},
	{385, "i32.neg", 0, 0, 0},
	{386, "i32.mul", 0, 0, 0},
	{387, "i32.div", 0, 0, 0},
	{388, "i32.mod", 0, 0, 0},
	{389, "i32.gt", 0, 0, 0},
	{390, "i32.gteq", 0, 0, 0},
	{391, "i32.lt", 0, 0, 0},
	{392, "i32.lteq", 0, 0, 0},
	{393, "i32.print", 0, 0, 0},
	{394, "i32.abs", 0, 0, 0},
	{395, "i32.max", 0, 0, 0},
	{396, "i32.min", 0, 0, 0},
	{397, "i32.rand", 0, 0, 0},
	{398, "i64.eq", 0, 0, 0},
	{399, "i64.uneq", 0, 0, 0},
	{400, "i64.bitand", 0, 0, 0},
	{401, "i64.bitor", 0, 0, 0},
	{402, "i64.bitxor", 0, 0, 0},
	{403, "i64.bitclear", 0, 0, 0},
	{404, "i64.bitshl", 0, 0, 0},
	{405, "i64.bitshr", 0, 0, 0},
	{406, "i64.add", 0, 0, 0},
	{407, "i64.sub", 0, 0, 0},
	{408, "i64.neg", 0, 0, 0},
	{409, "i64.mul", 0, 0, 0},
	{410, "i64.div", 0, 0, 0},
	{411, "i64.mod", 0, 0, 0},
	{412, "i64.gt", 0, 0, 0},
	{413, "i64.gteq", 0, 0, 0},
	{414, "i64.lt", 0, 0, 0},
	{415, "i64.lteq", 0, 0, 0},
	{416, "i64.print", 0, 0, 0},
	{417, "i64.abs", 0, 0, 0},
	{418, "i64.max", 0, 0, 0},
	{419, "i64.min", 0, 0, 0},
	{420, "i64.rand", 0, 0, 0},
	{421, "ui8.eq", 0, 0, 0},
	{422, "ui8.uneq", 0, 0, 0},
	{423, "ui8.bitand", 0, 0, 0},
	{424, "ui8.bitor", 0, 0, 0},
	{425, "ui8.bitxor", 0, 0, 0},
	{426, "ui8.bitclear", 0, 0, 0},
	{427, "ui8.bitshl", 0, 0, 0},
	{428, "ui8.bitshr", 0, 0, 0},
	{429, "ui8.add", 0, 0, 0},
	{430, "ui8.sub", 0, 0, 0},
	{431, "ui8.mul", 0, 0, 0},
	{432, "ui8.div", 0, 0, 0},
	{433, "ui8.mod", 0, 0, 0},
	{434, "ui8.gt", 0, 0, 0},
	{435, "ui8.gteq", 0, 0, 0},
	{436, "ui8.lt", 0, 0, 0},
	{437, "ui8.lteq", 0, 0, 0},
	{438, "ui8.print", 0, 0, 0},
	{439, "ui8.max", 0, 0, 0},
	{440, "ui8.min", 0, 0, 0},
	{441, "ui8.rand", 0, 0, 0},
	{442, "ui16.eq", 0, 0, 0},
	{443, "ui16.uneq", 0, 0, 0},
	{444, "ui16.bitand", 0, 0, 0},
	{445, "ui16.bitor", 0, 0, 0},
	{446, "ui16.bitxor", 0, 0, 0},
	{447, "ui16.bitclear", 0, 0, 0},
	{448, "ui16.bitshl", 0, 0, 0},
	{449, "ui16.bitshr", 0, 0, 0},
	{450, "ui16.add", 0, 0, 0},
	{451, "ui16.sub", 0, 0, 0},
	{452, "ui16.mul", 0, 0, 0},
	{453, "ui16.div", 0, 0, 0},
	{454, "ui16.mod", 0, 0, 0},
	{455, "ui16.gt", 0, 0, 0},
	{456, "ui16.gteq", 0, 0, 0},
	{457, "ui16.lt", 0, 0, 0},
	{458, "ui16.lteq", 0, 0, 0},
	{459, "ui16.print", 0, 0, 0},
	{460, "ui16.max", 0, 0, 0},
	{461, "ui16.min", 0, 0, 0},
	{462, "ui16.rand", 0, 0, 0},
	{463, "ui32.eq", 0, 0, 0},
	{464, "ui32.uneq", 0, 0, 0},
	{465, "ui32.bitand", 0, 0, 0},
	{466, "ui32.bitor", 0, 0, 0},
	{467, "ui32.bitxor", 0, 0, 0},
	{468, "ui32.bitclear", 0, 0, 0},
	{469, "ui32.bitshl", 0, 0, 0},
	{470, "ui32.bitshr", 0, 0, 0},
	{471, "ui32.add", 0, 0, 0},
	{472, "ui32.sub", 0, 0, 0},
	{473, "ui32.mul", 0, 0, 0},
	{474, "ui32.div", 0, 0, 0},
	{475, "ui32.mod", 0, 0, 0},
	{476, "ui32.gt", 0, 0, 0},
	{477, "ui32.gteq", 0, 0, 0},
	{478, "ui32.lt", 0, 0, 0},
	{479, "ui32.lteq", 0, 0, 0},
	{480, "ui32.print", 0, 0, 0},
	{481, "ui32.max", 0, 0, 0},
	{482, "ui32.min", 0, 0, 0},
	{483, "ui32.rand", 0, 0, 0},
	{484, "ui64.eq", 0, 0, 0},
	{485, "ui64.uneq", 0, 0, 0},
	{486, "ui64.bitand", 0, 0, 0},
	{487, "ui64.bitor", 0, 0, 0},
	{488, "ui64.bitxor", 0, 0, 0},
	{489, "ui64.bitclear", 0, 0, 0},
	{490, "ui64.bitshl", 0, 0, 0},
	{491, "ui64.bitshr", 0, 0, 0},
	{492, "ui64.add", 0, 0, 0},
	{493, "ui64.sub", 0, 0, 0},
	{494, "ui64.mul", 0, 0, 0},
	{495, "ui64.div", 0, 0, 0},
	{496, "ui64.mod", 0, 0, 0},
	{497, "ui64.gt", 0, 0, 0},
	{498, "ui64.gteq", 0, 0, 0},
	{499, "ui64.lt", 0, 0, 0},
	{500, "ui64.lteq", 0, 0, 0},
	{501, "ui64.print", 0, 0, 0},
	{502, "ui64.max", 0, 0, 0},
	{503, "ui64.min", 0, 0, 0},
	{504, "ui64.rand", 0, 0, 0},
	{505, "f32.eq", 0, 0, 0},
	{506, "f32.uneq", 0, 0, 0},
	{507, "f32.add", 0, 0, 0},
	{508, "f32.sub", 0, 0, 0},
	{509, "f32.neg", 0, 0, 0},
	{510, "f32.mul", 0, 0, 0},
	{511, "f32.div", 0, 0, 0},
	{512, "f32.mod", 0, 0, 0},
	{513, "f32.gt", 0, 0, 0},
	{514, "f32.gteq", 0, 0, 0},
	{515, "f32.lt", 0, 0, 0},
	{516, "f32.lteq", 0, 0, 0},
	{517, "f32.isnan", 0, 0, 0},
	{518, "f32.print", 0, 0, 0},
	{519, "f32.abs", 0, 0, 0},
	{520, "f32.pow", 0, 0, 0},
	{521, "f32.acos", 0, 0, 0},
	{522, "f32.cos", 0, 0, 0},
	{523, "f32.asin", 0, 0, 0},
	{524, "f32.sin", 0, 0, 0},
	{525, "f32.sqrt", 0, 0, 0},
	{526, "f32.log", 0, 0, 0},
	{527, "f32.log2", 0, 0, 0},
	{528, "f32.log10", 0, 0, 0},
	{529, "f32.max", 0, 0, 0},
	{530, "f32.min", 0, 0, 0},
	{531, "f32.rand", 0, 0, 0},
	{532, "f64.eq", 0, 0, 0},
	{533, "f64.uneq", 0, 0, 0},
	{534, "f64.add", 0, 0, 0},
	{535, "f64.sub", 0, 0, 0},
	{536, "f64.neg", 0, 0, 0},
	{537, "f64.mul", 0, 0, 0},
	{538, "f64.div", 0, 0, 0},
	{539, "f64.mod", 0, 0, 0},
	{540, "f64.gt", 0, 0, 0},
	{541, "f64.gteq", 0, 0, 0},
	{542, "f64.lt", 0, 0, 0},
	{543, "f64.lteq", 0, 0, 0},
	{544, "f64.isnan", 0, 0, 0},
	{545, "f64.print", 0, 0, 0},
	{546, "f64.abs", 0, 0, 0},
	{547, "f64.pow", 0, 0, 0},
	{548, "f64.acos", 0, 0, 0},
	{549, "f64.cos", 0, 0, 0},
	{550, "f64.asin", 0, 0, 0},
	{551, "f64.sin", 0, 0, 0},
	{552, "f64.sqrt", 0, 0, 0},
	{553, "f64.log", 0, 0, 0},
	{554, "f64.log2", 0, 0, 0},
	{555, "f64.log10", 0, 0, 0},
	{556, "f64.max", 0, 0, 0},
	{557, "f64.min", 0, 0, 0},
	{558, "f64.rand", 0, 0, 0},
	{559, "str.eq", 0, 2611200001, 2711200001},   // 559 str.eq: added 0000000000, deprecated 2611200001, reassignable from 2711200001
	{560, "str.uneq", 0, 2611200001, 2711200001}, // 560 str.uneq: added 0000000000, deprecated 2611200001, reassignable from 2711200001
	{561, "string.Concatenation", 0, 0, 0},
	{562, "string.ParseDecimalI8", 0, 0, 0},
	{563, "string.ParseDecimalI16", 0, 0, 0},
	{564, "string.ParseDecimalI32", 0, 0, 0},
	{565, "string.ParseDecimalI64", 0, 0, 0},
	{566, "string.ParseDecimalUI8", 0, 0, 0},
	{567, "string.ParseDecimalUI16", 0, 0, 0},
	{568, "string.ParseDecimalUI32", 0, 0, 0},
	{569, "string.ParseDecimalUI64", 0, 0, 0},
	{570, "string.ParseFloatF32", 0, 0, 0},
	{571, "string.ParseFloatF64", 0, 0, 0},
	{572, "string.PrintLine", 0, 0, 0},
	{573, "string.SubstringByByteRange", 0, 0, 0},
	{574, "string.ByteIndexOfFirstSubstring", 0, 0, 0},
	{575, "string.ByteIndexOfLastSubstring", 0, 0, 0},
	{576, "string.TrimSurroundingWhitespace", 0, 0, 0},
	{577, "panicIf", 0, 0, 0},
	{578, "panicIfNot", 0, 0, 0},
	{579, "strerror", 0, 0, 0},
	{580, "aff.print", 0, 2611250002, 2711250001},
	{581, "aff.query", 0, 2611250002, 2711250001},
	{582, "str.lt", 0, 2611200001, 2711200001},   // 582 str.lt: added 0000000000, deprecated 2611200001, reassignable from 2711200001
	{583, "str.lteq", 0, 2611200001, 2711200001}, // 583 str.lteq: added 0000000000, deprecated 2611200001, reassignable from 2711200001
	{584, "str.gt", 0, 2611200001, 2711200001},   // 584 str.gt: added 0000000000, deprecated 2611200001, reassignable from 2711200001
	{585, "str.gteq", 0, 2611200001, 2711200001}, // 585 str.gteq: added 0000000000, deprecated 2611200001, reassignable from 2711200001
	{586, "string.EqualityByByteValue", 2611200001, 0, 0},
	{587, "string.EqualityByHeapPointer", 2611200001, 0, 0},
	{588, "string.OrderingByByteValue", 2611200001, 0, 0},
	{589, "ptr.eq", 2611200001, 0, 0},
	{590, "ptr.uneq", 2611200001, 0, 0},
	{591, "gl.Init", 0, 0, 0},
	{592, "gl.Destroy", 0, 2611240001, 2711240001},
	{593, "gl.Strs", 0, 2611240001, 2711240001},
	{594, "gl.Free", 0, 2611240001, 2711240001},
	{595, "gl.NewTexture", 0, 0, 0},
	{596, "gl.NewTextureCube", 0, 0, 0},
	{597, "gl.NewGIF", 0, 0, 0},
	{598, "gl.FreeGIF", 0, 0, 0},
	{599, "gl.GIFFrameToTexture", 0, 0, 0},
	{600, "gl.UploadImageToTexture", 0, 0, 0},
	{601, "gl.CxReleaseTexture", 0, 0, 0},
	{602, "gl.CxTextureGetPixel", 0, 0, 0},
	{603, "gl.AppendF32", 0, 0, 0},
	{604, "gl.AppendUI16", 0, 0, 0},
	{605, "gl.AppendUI32", 0, 0, 0},
	{606, "gl.MatrixMode", 0, 0, 0},
	{607, "gl.Rotatef", 0, 0, 0},
	{608, "gl.Translatef", 0, 0, 0},
	{609, "gl.LoadIdentity", 0, 0, 0},
	{610, "gl.PushMatrix", 0, 0, 0},
	{611, "gl.PopMatrix", 0, 0, 0},
	{612, "gl.EnableClientState", 0, 0, 0},
	{613, "gl.Color3f", 0, 0, 0},
	{614, "gl.Color4f", 0, 0, 0},
	{615, "gl.Begin", 0, 0, 0},
	{616, "gl.End", 0, 0, 0},
	{617, "gl.Normal3f", 0, 0, 0},
	{618, "gl.Vertex2f", 0, 0, 0},
	{619, "gl.Vertex3f", 0, 0, 0},
	{620, "gl.Lightfv", 0, 0, 0},
	{621, "gl.Frustum", 0, 0, 0},
	{622, "gl.TexEnvi", 0, 0, 0},
	{623, "gl.Ortho", 0, 0, 0},
	{624, "gl.Scalef", 0, 0, 0},
	{625, "gl.TexCoord2d", 0, 0, 0},
	{626, "gl.TexCoord2f", 0, 0, 0},
	{627, "gl.CullFace", 0, 0, 0},
	{628, "gl.FrontFace", 0, 0, 0},
	{629, "gl.Hint", 0, 0, 0},
	{630, "gl.Scissor", 0, 0, 0},
	{631, "gl.TexParameteri", 0, 0, 0},
	{632, "gl.TexImage2D", 0, 0, 0},
	{633, "gl.Clear", 0, 0, 0},
	{634, "gl.ClearColor", 0, 0, 0},
	{635, "gl.ClearStencil", 0, 0, 0},
	{636, "gl.ClearDepth", 0, 0, 0},
	{637, "gl.StencilMask", 0, 0, 0},
	{638, "gl.ColorMask", 0, 0, 0},
	{639, "gl.DepthMask", 0, 0, 0},
	{640, "gl.Disable", 0, 0, 0},
	{641, "gl.Enable", 0, 0, 0},
	{642, "gl.BlendFunc", 0, 0, 0},
	{643, "gl.StencilFunc", 0, 0, 0},
	{644, "gl.StencilOp", 0, 0, 0},
	{645, "gl.DepthFunc", 0, 0, 0},
	{646, "gl.GetError", 0, 0, 0},
	{647, "gl.GetTexLevelParameteriv", 0, 0, 0},
	{648, "gl.DepthRange", 0, 0, 0},
	{649, "gl.Viewport", 0, 0, 0},
	{650, "gl.DrawArrays", 0, 0, 0},
	{651, "gl.DrawElements", 0, 0, 0},
	{652, "gl.BindTexture", 0, 0, 0},
	{653, "gl.DeleteTextures", 0, 0, 0},
	{654, "gl.GenTextures", 0, 0, 0},
	{655, "gl.ActiveTexture", 0, 0, 0},
	{656, "gl.BlendFuncSeparate", 0, 0, 0},
	{657, "gl.BindBuffer", 0, 0, 0},
	{658, "gl.DeleteBuffers", 0, 0, 0},
	{659, "gl.GenBuffers", 0, 0, 0},
	{660, "gl.BufferData", 0, 0, 0},
	{661, "gl.BufferSubData", 0, 0, 0},
	{662, "gl.DrawBuffers", 0, 0, 0},
	{663, "gl.StencilOpSeparate", 0, 0, 0},
	{664, "gl.StencilFuncSeparate", 0, 0, 0},
	{665, "gl.StencilMaskSeparate", 0, 0, 0},
	{666, "gl.AttachShader", 0, 0, 0},
	{667, "gl.BindAttribLocation", 0, 0, 0},
	{668, "gl.CompileShader", 0, 0, 0},
	{669, "gl.CreateProgram", 0, 0, 0},
	{670, "gl.CreateShader", 0, 0, 0},
	{671, "gl.DeleteProgram", 0, 0, 0},
	{672, "gl.DeleteShader", 0, 0, 0},
	{673, "gl.DetachShader", 0, 0, 0},
	{674, "gl.EnableVertexAttribArray", 0, 0, 0},
	{675, "gl.GetAttribLocation", 0, 0, 0},
	{676, "gl.GetProgramiv", 0, 0, 0},
	{677, "gl.GetProgramInfoLog", 0, 0, 0},
	{678, "gl.GetShaderiv", 0, 0, 0},
	{679, "gl.GetShaderInfoLog", 0, 0, 0},
	{680, "gl.GetUniformLocation", 0, 0, 0},
	{681, "gl.LinkProgram", 0, 0, 0},
	{682, "gl.ShaderSource", 0, 0, 0},
	{683, "gl.UseProgram", 0, 0, 0},
	{684, "gl.Uniform1f", 0, 0, 0},
	{685, "gl.Uniform2f", 0, 0, 0},
	{686, "gl.Uniform3f", 0, 0, 0},
	{687, "gl.Uniform4f", 0, 0, 0},
	{688, "gl.Uniform1i", 0, 0, 0},
	{689, "gl.Uniform2i", 0, 0, 0},
	{690, "gl.Uniform3i", 0, 0, 0},
	{691, "gl.Uniform4i", 0, 0, 0},
	{692, "gl.Uniform1fv", 0, 0, 0},
	{693, "gl.Uniform2fv", 0, 0, 0},
	{694, "gl.Uniform3fv", 0, 0, 0},
	{695, "gl.Uniform4fv", 0, 0, 0},
	{696, "gl.Uniform1iv", 0, 0, 0},
	{697, "gl.Uniform2iv", 0, 0, 0},
	{698, "gl.Uniform3iv", 0, 0, 0},
	{699, "gl.Uniform4iv", 0, 0, 0},
	{700, "gl.UniformMatrix2fv", 0, 0, 0},
	{701, "gl.UniformMatrix3fv", 0, 0, 0},
	{702, "gl.UniformMatrix4fv", 0, 0, 0},
	{703, "gl.UniformV4F", 0, 0, 0},
	{704, "gl.UniformM44F", 0, 0, 0},
	{705, "gl.UniformM44FV", 0, 0, 0},
	{706, "gl.VertexAttribPointer", 0, 0, 0},
	{707, "gl.VertexAttribPointerI32", 0, 0, 0},
	{708, "gl.ClearBufferI", 0, 0, 0},
	{709, "gl.ClearBufferUI", 0, 0, 0},
	{710, "gl.ClearBufferF", 0, 0, 0},
	{711, "gl.BindRenderbuffer", 0, 0, 0},
	{712, "gl.DeleteRenderbuffers", 0, 0, 0},
	{713, "gl.GenRenderbuffers", 0, 0, 0},
	{714, "gl.RenderbufferStorage", 0, 0, 0},
	{715, "gl.BindFramebuffer", 0, 0, 0},
	{716, "gl.DeleteFramebuffers", 0, 0, 0},
	{717, "gl.GenFramebuffers", 0, 0, 0},
	{718, "gl.CheckFramebufferStatus", 0, 0, 0},
	{719, "gl.FramebufferTexture2D", 0, 0, 0},
	{720, "gl.FramebufferRenderbuffer", 0, 0, 0},
	{721, "gl.GenerateMipmap", 0, 0, 0},
	{722, "gl.BindVertexArray", 0, 0, 0},
	{723, "gl.BindVertexArrayCore", 0, 0, 0},
	{724, "gl.DeleteVertexArrays", 0, 0, 0},
	{725, "gl.DeleteVertexArraysCore", 0, 0, 0},
	{726, "gl.GenVertexArrays", 0, 0, 0},
	{727, "gl.GenVertexArraysCore", 0, 0, 0},
	{728, "glfw.Fullscreen", 0, 0, 0},
	{729, "glfw.Init", 0, 0, 0},
	{730, "glfw.WindowHint", 0, 0, 0},
	{731, "glfw.CreateWindow", 0, 0, 0},
	{732, "glfw.MakeContextCurrent", 0, 0, 0},
	{733, "glfw.ShouldClose", 0, 0, 0},
	{734, "glfw.SetShouldClose", 0, 0, 0},
	{735, "glfw.PollEvents", 0, 0, 0},
	{736, "glfw.SwapBuffers", 0, 0, 0},
	{737, "glfw.GetFramebufferSize", 0, 0, 0},
	{738, "glfw.GetWindowPos", 0, 0, 0},
	{739, "glfw.GetWindowSize", 0, 0, 0},
	{740, "glfw.GetTime", 0, 0, 0},
	{741, "glfw.SwapInterval", 0, 0, 0},
	{742, "glfw.SetStartCallback", 0, 0, 0},
	{743, "glfw.SetStopCallback", 0, 0, 0},
	{744, "glfw.SetKeyboardCallback", 0, 0, 0},
	{745, "glfw.SetMouseCallback", 0, 0, 0},
	{746, "glfw.SetFramebufferSizeCallback", 0, 0, 0},
	{747, "glfw.SetWindowPosCallback", 0, 0, 0},
	{748, "glfw.SetWindowSizeCallback", 0, 0, 0},
	{749, "glfw.SetKeyCallback", 0, 0, 0},
	{750, "glfw.SetMouseButtonCallback", 0, 0, 0},
	{751, "glfw.SetCursorPosCallback", 0, 0, 0},
	{752, "glfw.GetCursorPos", 0, 0, 0},
	{753, "glfw.SetInputMode", 0, 0, 0},
	{754, "glfw.SetWindowPos", 0, 0, 0},
	{755, "glfw.GetKey", 0, 0, 0},
	{756, "glfw.RegisterCallbackI32I32", 0, 0, 0},
	{757, "glfw.InvokeCallbackI32I32", 0, 0, 0},
	{758, "glfw.GetWindowContentScale", 0, 0, 0},
	{759, "glfw.GetMonitorContentScale", 0, 0, 0},
	{760, "gltext.LoadTrueType", 0, 0, 0},
	{761, "gltext.LoadTrueTypeCore", 0, 0, 0},
	{762, "gltext.Printf", 0, 0, 0},
	{763, "gltext.Metrics", 0, 0, 0},
	{764, "gltext.Texture", 0, 0, 0},
	{765, "gltext.NextGlyph", 0, 0, 0},
	{766, "gltext.GlyphBounds", 0, 0, 0},
	{767, "gltext.GlyphMetrics", 0, 0, 0},
	{768, "gltext.GlyphInfo", 0, 0, 0},
	{769, "al.LoadWav", 0, 0, 0},
	{770, "al.CloseDevice", 0, 0, 0},
	{771, "al.DeleteBuffers", 0, 0, 0},
	{772, "al.DeleteSources", 0, 0, 0},
	{773, "al.DeviceError", 0, 0, 0},
	{774, "al.Error", 0, 0, 0},
	{775, "al.Extensions", 0, 0, 0},
	{776, "al.OpenDevice", 0, 0, 0},
	{777, "al.PauseSources", 0, 0, 0},
	{778, "al.PlaySources", 0, 0, 0},
	{779, "al.Renderer", 0, 0, 0},
	{780, "al.RewindSources", 0, 0, 0},
	{781, "al.StopSources", 0, 0, 0},
	{782, "al.Vendor", 0, 0, 0},
	{783, "al.Version", 0, 0, 0},
	{784, "al.GenBuffers", 0, 0, 0},
	{785, "al.BufferData", 0, 0, 0},
	{786, "al.GenSources", 0, 0, 0},
	{787, "al.SourceBuffersProcessed", 0, 0, 0},
	{788, "al.SourceBuffersQueued", 0, 0, 0},
	{789, "al.SourceQueueBuffers", 0, 0, 0},
	{790, "al.SourceState", 0, 0, 0},
	{791, "al.SourceUnqueueBuffers", 0, 0, 0},
	{792, "string.ByteLength", 2611200002, 0, 0},
	{793, "string.BytesOfString", 2611200002, 0, 0},
	{794, "string.StringOfBytes", 2611200002, 0, 0},
	{795, "LibraryCall", 2611230001, 0, 0},
	{796, "cipher.HashOfBytes", 2611250003, 0, 0},
	{797, "cipher.HashStateNew", 2611250003, 0, 0},
	{798, "cipher.HashStateWrite", 2611250003, 0, 0},
	{799, "cipher.HashStateSum", 2611250003, 0, 0},
	{800, "cipher.HashStateRelease", 2611250003, 0, 0},
	{801, "cipher.SignatureVerify", 2611250003, 0, 0},
	{802, "cipher.SignatureRecoverPubKey", 2611250003, 0, 0},
	{803, "cipher.SignatureSign", 2611250003, 0, 0},
	{804, "cipher.KeyPairGenerate", 2611250003, 0, 0},
	{805, "net.Update", 2611250004, 0, 0},
	{806, "net.ReadyCount", 2611250004, 0, 0},
	{807, "net.ReadyNext", 2611250004, 0, 0},
	{808, "net.Clock", 2611250004, 0, 0},
	{809, "net.Read", 2611250004, 0, 0},
	{810, "net.Write", 2611250004, 0, 0},
	{811, "net.Close", 2611250004, 0, 0},
	{812, "net.TimeoutSet", 2611250004, 0, 0},
	{813, "net.TCPListen", 2611250004, 0, 0},
	{814, "net.TCPDial", 2611250004, 0, 0},
	{815, "net.UDPListen", 2611250004, 0, 0},
	{816, "net.UDPDial", 2611250004, 0, 0},
	{817, "net.UDPReadFrom", 2611250004, 0, 0},
	{818, "net.UDPWriteTo", 2611250004, 0, 0},
	{819, "net.UDPPeerResolve", 2611250004, 0, 0},
	{820, "os.GetWorkingDirectory", 2611250005, 0, 0},
	{821, "os.LogFile", 2611250005, 0, 0},
	{822, "os.Open", 2611250005, 0, 0},
	{823, "os.Create", 2611250005, 0, 0},
	{824, "os.Close", 2611250005, 0, 0},
	{825, "os.Seek", 2611250005, 0, 0},
	{826, "os.ReadStr", 2611250005, 0, 0},
	{827, "os.ReadF64", 2611250005, 0, 0},
	{828, "os.ReadF32", 2611250005, 0, 0},
	{829, "os.ReadUI64", 2611250005, 0, 0},
	{830, "os.ReadUI32", 2611250005, 0, 0},
	{831, "os.ReadUI16", 2611250005, 0, 0},
	{832, "os.ReadUI8", 2611250005, 0, 0},
	{833, "os.ReadI64", 2611250005, 0, 0},
	{834, "os.ReadI32", 2611250005, 0, 0},
	{835, "os.ReadI16", 2611250005, 0, 0},
	{836, "os.ReadI8", 2611250005, 0, 0},
	{837, "os.ReadBOOL", 2611250005, 0, 0},
	{838, "os.ReadF64Slice", 2611250005, 0, 0},
	{839, "os.ReadF32Slice", 2611250005, 0, 0},
	{840, "os.ReadUI64Slice", 2611250005, 0, 0},
	{841, "os.ReadUI32Slice", 2611250005, 0, 0},
	{842, "os.ReadUI16Slice", 2611250005, 0, 0},
	{843, "os.ReadUI8Slice", 2611250005, 0, 0},
	{844, "os.ReadI64Slice", 2611250005, 0, 0},
	{845, "os.ReadI32Slice", 2611250005, 0, 0},
	{846, "os.ReadI16Slice", 2611250005, 0, 0},
	{847, "os.ReadI8Slice", 2611250005, 0, 0},
	{848, "os.ReadAllText", 2611250005, 0, 0},
	{849, "os.WriteStr", 2611250005, 0, 0},
	{850, "os.WriteF64", 2611250005, 0, 0},
	{851, "os.WriteF32", 2611250005, 0, 0},
	{852, "os.WriteUI64", 2611250005, 0, 0},
	{853, "os.WriteUI32", 2611250005, 0, 0},
	{854, "os.WriteUI16", 2611250005, 0, 0},
	{855, "os.WriteUI8", 2611250005, 0, 0},
	{856, "os.WriteI64", 2611250005, 0, 0},
	{857, "os.WriteI32", 2611250005, 0, 0},
	{858, "os.WriteI16", 2611250005, 0, 0},
	{859, "os.WriteI8", 2611250005, 0, 0},
	{860, "os.WriteBOOL", 2611250005, 0, 0},
	{861, "os.WriteF64Slice", 2611250005, 0, 0},
	{862, "os.WriteF32Slice", 2611250005, 0, 0},
	{863, "os.WriteUI64Slice", 2611250005, 0, 0},
	{864, "os.WriteUI32Slice", 2611250005, 0, 0},
	{865, "os.WriteUI16Slice", 2611250005, 0, 0},
	{866, "os.WriteUI8Slice", 2611250005, 0, 0},
	{867, "os.WriteI64Slice", 2611250005, 0, 0},
	{868, "os.WriteI32Slice", 2611250005, 0, 0},
	{869, "os.WriteI16Slice", 2611250005, 0, 0},
	{870, "os.WriteI8Slice", 2611250005, 0, 0},
	{871, "StartCPUProfile", 2611250005, 0, 0},
	{872, "StopCPUProfile", 2611250005, 0, 0},
	{873, "os.OpenReadWrite", 2611250005, 0, 0},
	{874, "os.Sync", 2611250005, 0, 0},
	{875, "os.Remove", 2611250005, 0, 0},
	{876, "os.ArgCount", 2611270001, 0, 0},
	{877, "os.ArgRead", 2611270001, 0, 0},
	{878, "os.InputLineRead", 2611270001, 0, 0},
	{879, "os.OutputFlush", 2611270002, 0, 0},
	{880, "reflect.CxTypeOfValueGet", 2611280001, 0, 0},
	{881, "reflect.CxTypeKindGet", 2611280001, 0, 0},
	{882, "reflect.CxTypeNameGet", 2611280001, 0, 0},
	{883, "reflect.CxTypeSizeInBytesGet", 2611280001, 0, 0},
	{884, "reflect.CxTypeAlignmentInBytesGet", 2611280001, 0, 0},
	{885, "reflect.CxStructFieldCountGet", 2611280001, 0, 0},
	{886, "reflect.CxStructFieldNameGet", 2611280001, 0, 0},
	{887, "reflect.CxStructFieldTypeGet", 2611280001, 0, 0},
	{888, "reflect.CxStructFieldOffsetInBytesGet", 2611280001, 0, 0},
	{889, "reflect.CxStructFieldOrdinalByNameGet", 2611280001, 0, 0},
	{890, "reflect.CxStructFieldValueRead", 2611280001, 0, 0},
	{891, "reflect.CxStructFieldValueWrite", 2611280001, 0, 0},
	{892, "reflect.CxStructMethodCountGet", 2611280001, 0, 0},
	{893, "reflect.CxStructMethodNameGet", 2611280001, 0, 0},
	{894, "reflect.CxStructMethodFunctionGet", 2611280001, 0, 0},
	{895, "reflect.CxArrayLengthGet", 2611280001, 0, 0},
	{896, "reflect.CxArrayElementTypeGet", 2611280001, 0, 0},
	{897, "reflect.CxSliceElementTypeGet", 2611280001, 0, 0},
	{898, "reflect.CxPointerElementTypeGet", 2611280001, 0, 0},
	{899, "reflect.CxFunctionNameGet", 2611280001, 0, 0},
	{900, "reflect.CxFunctionInputCountGet", 2611280001, 0, 0},
	{901, "reflect.CxFunctionInputTypeGet", 2611280001, 0, 0},
	{902, "reflect.CxFunctionOutputCountGet", 2611280001, 0, 0},
	{903, "reflect.CxFunctionOutputTypeGet", 2611280001, 0, 0},
	{904, "reflect.CxStringPoolTextRead", 2611280001, 0, 0},
	{905, "serialize.CxSerializeEncodedSizeInBytesGet", 2611280002, 0, 0},
	{906, "serialize.CxSerializeValueEncode", 2611280002, 0, 0},
	{907, "serialize.CxSerializeValueDecode", 2611280002, 0, 0},
	{908, "meta.CxStructDefinitionBegin", 2611280003, 0, 0},
	{909, "meta.CxStructDefinitionFieldAppend", 2611280003, 0, 0},
	{910, "meta.CxStructDefinitionMethodAppend", 2611280003, 0, 0},
	{911, "meta.CxStructDefinitionFinish", 2611280003, 0, 0},
	{912, "meta.CxArrayTypeCreate", 2611280003, 0, 0},
	{913, "meta.CxSliceTypeCreate", 2611280003, 0, 0},
	{914, "meta.CxPointerTypeCreate", 2611280003, 0, 0},
	{915, "meta.CxFunctionDefinitionBegin", 2611280003, 0, 0},
	{916, "meta.CxFunctionDefinitionInputAppend", 2611280003, 0, 0},
	{917, "meta.CxFunctionDefinitionOutputAppend", 2611280003, 0, 0},
	{918, "meta.CxFunctionDefinitionFinish", 2611280003, 0, 0},
	{919, "meta.CxPackageDefinitionBegin", 2611280003, 0, 0},
	{920, "meta.CxPackageDefinitionFinish", 2611280003, 0, 0},
	{921, "meta.CxPackageDefinitionNameGet", 2611280003, 0, 0},
	{922, "meta.CxStringPoolTextAppend", 2611280003, 0, 0},
	{923, "cxir.CxProgramImageCurrentGet", 2611280004, 0, 0},
	{924, "cxir.CxProgramImageCreate", 2611280004, 0, 0},
	{925, "cxir.CxProgramImageFunctionCountGet", 2611280004, 0, 0},
	{926, "cxir.CxProgramImageEntryMainFunctionGet", 2611280004, 0, 0},
	{927, "cxir.CxProgramImageEntryInitFunctionGet", 2611280004, 0, 0},
	{928, "cxir.CxProgramImageStackSizeInBytesGet", 2611280004, 0, 0},
	{929, "cxir.CxProgramImageDataStartGet", 2611280004, 0, 0},
	{930, "cxir.CxProgramImageDataRead", 2611280004, 0, 0},
	{931, "cxir.CxProgramImageDataWrite", 2611280004, 0, 0},
	{932, "cxir.CxProgramImageFileEncode", 2611280004, 0, 0},
	{933, "cxir.CxProgramImageFileDecode", 2611280004, 0, 0},
	{934, "cxir.CxProgramImageRun", 2611280004, 0, 0},
	{935, "cxir.CxProgramFunctionNameGet", 2611280004, 0, 0},
	{936, "cxir.CxProgramFunctionFrameSizeInBytesGet", 2611280004, 0, 0},
	{937, "cxir.CxProgramFunctionInputCountGet", 2611280004, 0, 0},
	{938, "cxir.CxProgramFunctionInputSlotRead", 2611280004, 0, 0},
	{939, "cxir.CxProgramFunctionOutputCountGet", 2611280004, 0, 0},
	{940, "cxir.CxProgramFunctionOutputSlotRead", 2611280004, 0, 0},
	{941, "cxir.CxProgramFunctionLocalCountGet", 2611280004, 0, 0},
	{942, "cxir.CxProgramFunctionLocalRead", 2611280004, 0, 0},
	{943, "cxir.CxProgramFunctionAppend", 2611280004, 0, 0},
	{944, "cxir.CxProgramFunctionInstructionCountGet", 2611280004, 0, 0},
	{945, "cxir.CxProgramFunctionInstructionRead", 2611280004, 0, 0},
	{946, "cxir.CxProgramFunctionInstructionWrite", 2611280004, 0, 0},
	{947, "cxir.CxProgramFunctionInstructionAppend", 2611280004, 0, 0},
	{948, "cxir.CxOpcodeNameGet", 2611280004, 0, 0},
	{949, "cxir.CxOpcodeByNameGet", 2611280004, 0, 0},
	{950, "cxir.CxOpcodeLibraryRequiredGet", 2611280004, 0, 0},
	{951, "cxir.CxSourceLineAtProgramCounterRead", 2611280004, 0, 0},
	{952, "cxir.CxSourceFileNameGet", 2611280004, 0, 0},
	{953, "cxir.CxProgramImageEntryMainFunctionSet", 2611280004, 0, 0},
	{954, "cxir.CxProgramLocalNameGet", 2611280004, 0, 0},
	{955, "cxir.CxStringPoolTextAppend", 2611280004, 0, 0},
	{956, "cxir.CxStringPoolTextRead", 2611280004, 0, 0},
	{957, "cxir.CxProgramImageRelease", 2611280005, 0, 0},
	{958, "compiler.CxCompilerSourceFileAppend", 2611280005, 0, 0},
	{959, "compiler.CxCompilerSourceParse", 2611280005, 0, 0},
	{960, "compiler.CxCompilerProgramTypeCheck", 2611280005, 0, 0},
	{961, "compiler.CxCompilerProgramLower", 2611280005, 0, 0},
	{962, "compiler.CxCompilerProgramCompile", 2611280005, 0, 0},
	{963, "compiler.CxCompilerErrorCountGet", 2611280005, 0, 0},
	{964, "compiler.CxCompilerErrorMessageRead", 2611280005, 0, 0},
	{965, "compiler.CxCompilerErrorSourceLineGet", 2611280005, 0, 0},
	{966, "compiler.CxAstPackageCountGet", 2611280005, 0, 0},
	{967, "compiler.CxAstPackageNameGet", 2611280005, 0, 0},
	{968, "compiler.CxAstPackageFunctionCountGet", 2611280005, 0, 0},
	{969, "compiler.CxAstPackageFunctionGet", 2611280005, 0, 0},
	{970, "compiler.CxAstPackageStructCountGet", 2611280005, 0, 0},
	{971, "compiler.CxAstPackageStructGet", 2611280005, 0, 0},
	{972, "compiler.CxAstPackageGlobalCountGet", 2611280005, 0, 0},
	{973, "compiler.CxAstPackageGlobalNameGet", 2611280005, 0, 0},
	{974, "compiler.CxCompilerAstRelease", 2611280005, 0, 0},
	{975, "os.DirectoryCreate", 2611290001, 0, 0},
	{976, "os.DirectoryRemove", 2611290001, 0, 0},
	{977, "os.DirectoryList", 2611290001, 0, 0},
	{978, "osproc.RunOutputSplit", 2611290002, 0, 0},
	{979, "osproc.RunStart", 2611290002, 0, 0},
	{980, "osproc.RunPoll", 2611290002, 0, 0},
	{981, "osproc.RunKill", 2611290002, 0, 0},
	{982, "osproc.RunWait", 2611290002, 0, 0},
	{983, "osproc.EnvironmentVariableRead", 2611290002, 0, 0},
	{984, "cipher.Sha256OfBytes", 2611290004, 0, 0},
	{985, "cipher.HmacSha256OfBytes", 2611290004, 0, 0},
	{986, "cipher.ChaCha20Poly1305Seal", 2611290004, 0, 0},
	{987, "cipher.ChaCha20Poly1305Open", 2611290004, 0, 0},
	{988, "cipher.PubKeyOfSecKey", 2611290004, 0, 0},
	{989, "cipher.EcdhSharedSecret", 2611290004, 0, 0},
	{990, "cipher.MlKem768KeyPairGenerate", 2611290004, 0, 0},
	{991, "cipher.MlKem768EncapsulationKeyOfSeed", 2611290004, 0, 0},
	{992, "cipher.MlKem768Encapsulate", 2611290004, 0, 0},
	{993, "cipher.MlKem768EncapsulateDerandomized", 2611290004, 0, 0},
	{994, "cipher.MlKem768Decapsulate", 2611290004, 0, 0},
	{995, "i8.bitnot", 2611300002, 0, 0},
	{996, "i16.bitnot", 2611300002, 0, 0},
	{997, "i32.bitnot", 2611300002, 0, 0},
	{998, "i64.bitnot", 2611300002, 0, 0},
	{999, "ui8.bitnot", 2611300002, 0, 0},
	{1000, "ui16.bitnot", 2611300002, 0, 0},
	{1001, "ui32.bitnot", 2611300002, 0, 0},
	{1002, "ui64.bitnot", 2611300002, 0, 0},
	{1003, "f64.Bits", 2611300003, 0, 0},
	{1004, "f64.OfBits", 2611300003, 0, 0},
	{1005, "f32.Bits", 2611300003, 0, 0},
	{1006, "f32.OfBits", 2611300003, 0, 0},
	{1007, "os.TerminalSizeGet", 2612010001, 0, 0},
	{1008, "os.TerminalClear", 2612010001, 0, 0},
	{1009, "os.TerminalCursorMove", 2612010001, 0, 0},
	{1010, "os.TerminalCursorVisibleSet", 2612010001, 0, 0},
	{1011, "os.TerminalStyleSet", 2612010001, 0, 0},
	{1012, "os.TerminalRawSet", 2612010001, 0, 0},
	{1013, "os.TerminalKeyRead", 2612010001, 0, 0},
	{1014, "f32.exp", 2612180001, 0, 0},
	{1015, "f32.tan", 2612180001, 0, 0},
	{1016, "f32.atan", 2612180001, 0, 0},
	{1017, "f32.atan2", 2612180001, 0, 0},
	{1018, "f32.tanh", 2612180001, 0, 0},
	{1019, "f32.floor", 2612180001, 0, 0},
	{1020, "f64.exp", 2612180001, 0, 0},
	{1021, "f64.tan", 2612180001, 0, 0},
	{1022, "f64.atan", 2612180001, 0, 0},
	{1023, "f64.atan2", 2612180001, 0, 0},
	{1024, "f64.tanh", 2612180001, 0, 0},
	{1025, "f64.floor", 2612180001, 0, 0},
	{1026, "glfw.SetScrollCallback", 2612180002, 0, 0},
	{1027, "gl.DrawArraysInstanced", 2612180003, 0, 0},
	{1028, "gl.VertexAttribDivisor", 2612180003, 0, 0},
	{1029, "gl.DisableVertexAttribArray", 2612180004, 0, 0},
	{1030, "gl.DisableClientState", 2612180004, 0, 0},
	{1031, "gl.VertexAttrib4f", 2612180004, 0, 0},
	{1032, "gl.GetExtension", 2612190001, 0, 0},
	{1033, "gl.ReadPixels", 2612190001, 0, 0},
	{1034, "gl.GetBufferSubData", 2612190001, 0, 0},
	{1035, "gl.TransformFeedbackVaryings", 2612190001, 0, 0},
	{1036, "gl.BindBufferBase", 2612190001, 0, 0},
	{1037, "gl.BeginTransformFeedback", 2612190001, 0, 0},
	{1038, "gl.EndTransformFeedback", 2612190001, 0, 0},
	{1039, "gl.GenTransformFeedbacks", 2612190001, 0, 0},
	{1040, "gl.BindTransformFeedback", 2612190001, 0, 0},
	{1041, "gl.DeleteTransformFeedbacks", 2612190001, 0, 0},
	{1042, "FunctionValueCall", 2612190002, 0, 0},
	{1043, "net.WriteWaitSet", 2612230001, 0, 0},
	{1044, "net.ReadPauseSet", 2612230001, 0, 0},
	{1045, "cx-host-abi.test_sum-product", 2612280001, 0, 0},
	{1046, "cx-host-abi.string_create", 2612280001, 0, 0},
	{1047, "cx-host-abi.string_reference-remove", 2612280001, 0, 0},
	{1048, "cx-host-abi.buffer_create", 2612280001, 0, 0},
	{1049, "cx-host-abi.buffer_reference-add", 2612280001, 0, 0},
	{1050, "cx-host-abi.buffer_reference-remove", 2612280001, 0, 0},
	{1051, "cx-host-abi.buffer_bytes-write", 2612280001, 0, 0},
	{1052, "cx-host-abi.buffer_bytes-read", 2612280001, 0, 0},
	{1053, "cx-host-abi.file_open-read", 2612280002, 0, 0},
	{1054, "cx-host-abi.file_open-write", 2612280002, 0, 0},
	{1055, "cx-host-abi.file_open-append", 2612280002, 0, 0},
	{1056, "cx-host-abi.file_create", 2612280002, 0, 0},
	{1057, "cx-host-abi.file_close", 2612280002, 0, 0},
	{1058, "cx-host-abi.file_bytes-read", 2612280002, 0, 0},
	{1059, "cx-host-abi.file_bytes-write", 2612280002, 0, 0},
	{1060, "cx-host-abi.file_size-read", 2612280002, 0, 0},
	{1061, "cx-host-abi.file_remove", 2612280002, 0, 0},
	{1062, "cx-host-abi.clock-monotonic_nanoseconds-read", 2612280003, 0, 0},
	{1063, "cx-host-abi.random_i64-generate", 2612280003, 0, 0},
	{1064, "cx-host-abi.clock-wall_nanoseconds-read", 2612280003, 0, 0},
	{1065, "cx-host-abi.clock-monotonic_nanoseconds-wait", 2612280004, 0, 0},
}

// OpcodeRenameTable is every opcode rename, in version order. A renamed opcode
// keeps its number and its row in OpcodeLifecycleTable, which holds the new
// name, and the old name cannot be called. Read only.
var OpcodeRenameTable = [...]OpcodeRename{
	// number, old name, new name, version renamed
	{561, "str.concat", "string.Concatenation", 2611200002},
	{562, "str.i8", "string.ParseDecimalI8", 2611200002},
	{563, "str.i16", "string.ParseDecimalI16", 2611200002},
	{564, "str.i32", "string.ParseDecimalI32", 2611200002},
	{565, "str.i64", "string.ParseDecimalI64", 2611200002},
	{566, "str.ui8", "string.ParseDecimalUI8", 2611200002},
	{567, "str.ui16", "string.ParseDecimalUI16", 2611200002},
	{568, "str.ui32", "string.ParseDecimalUI32", 2611200002},
	{569, "str.ui64", "string.ParseDecimalUI64", 2611200002},
	{570, "str.f32", "string.ParseFloatF32", 2611200002},
	{571, "str.f64", "string.ParseFloatF64", 2611200002},
	{572, "str.print", "string.PrintLine", 2611200002},
	{573, "str.substr", "string.SubstringByByteRange", 2611200002},
	{574, "str.index", "string.ByteIndexOfFirstSubstring", 2611200002},
	{575, "str.lastindex", "string.ByteIndexOfLastSubstring", 2611200002},
	{576, "str.trimspace", "string.TrimSurroundingWhitespace", 2611200002},
	{586, "str.equal_by_value", "string.EqualityByByteValue", 2611200002},
	{587, "str.equal_by_pointer", "string.EqualityByHeapPointer", 2611200002},
	{588, "str.compare_by_value", "string.OrderingByByteValue", 2611200002},
	{756, "glfw.func_i32_i32", "glfw.RegisterCallbackI32I32", 2611200002},
	{757, "glfw.call_i32_i32", "glfw.InvokeCallbackI32I32", 2611200002},
	{978, "os.RunOutputSplit", "osproc.RunOutputSplit", 2611290003},
	{979, "os.RunStart", "osproc.RunStart", 2611290003},
	{980, "os.RunPoll", "osproc.RunPoll", 2611290003},
	{981, "os.RunKill", "osproc.RunKill", 2611290003},
	{982, "os.RunWait", "osproc.RunWait", 2611290003},
	{983, "os.EnvironmentVariableRead", "osproc.EnvironmentVariableRead", 2611290003},
}

// OpcodeRenamed follows the renames of the former opcode name old and returns
// the last one, so its NewName is the current name.
func OpcodeRenamed(old CXBuiltinName) (OpcodeRename, bool) {
	var last OpcodeRename
	found := false
	for _, rename := range OpcodeRenameTable {
		if rename.BuiltinNameOld == old || (found && rename.BuiltinNameOld == last.BuiltinNameNew && rename.Code == last.Code) {
			last, found = rename, true
		}
	}
	return last, found
}

// opcodeRenamesOf returns the renames of row in version order.
func opcodeRenamesOf(row OpcodeLifecycle) []OpcodeRename {
	var renames []OpcodeRename
	for _, rename := range OpcodeRenameTable {
		if rename.Code == row.Code && rename.Version > row.VersionAdded && (row.VersionDeprecated == 0 || rename.Version <= row.VersionDeprecated) {
			renames = append(renames, rename)
		}
	}
	return renames
}

// OpcodeNameAt returns the name row had in version.
func OpcodeNameAt(row OpcodeLifecycle, version int64) CXBuiltinName {
	for _, rename := range opcodeRenamesOf(row) {
		if rename.Version > version {
			return rename.BuiltinNameOld
		}
	}
	return row.BuiltinName
}

// Named opcodes. Each value is its number in OpcodeLifecycleTable. The
// START_ and END_ markers bound the operator ranges and are not opcodes.
// nolint golint
const (
	OpIdentity        = 1
	OpJmp             = 2
	OpAbsJmp          = 3
	OpJmpEq           = 4
	OpJmpUneq         = 5
	OpJmpGt           = 6
	OpJmpGteq         = 7
	OpJmpLt           = 8
	OpJmpLteq         = 9
	OpJmpZero         = 10
	OpJmpNotZero      = 11
	OpNop             = 12
	OpGoto            = 13
	OpBreak           = 14
	OpContinue        = 15
	OpDebugPrintStack = 16
	OpSerialize       = 17
	OpDeserialize     = 18

	StartOfOperators           = 19
	StartOfComparisonOperators = 38
	OpEqual                    = 39
	OpUnequal                  = 40
	OpLt                       = 41
	OpGt                       = 42
	OpLteq                     = 43
	OpGteq                     = 44
	EndOfComparisonOperators   = 45
	StartOfArithmeticOperators = 72
	OpBitand                   = 73
	OpBitor                    = 74
	OpBitxor                   = 75
	OpBitclear                 = 76
	OpBitshl                   = 77
	OpBitshr                   = 78
	OpMul                      = 79
	OpDiv                      = 80
	OpMod                      = 81
	OpAdd                      = 82
	OpSub                      = 83
	OpNeg                      = 84
	OpBitnot                   = 85
	EndOfArithmeticOperators   = 86
	EndOfOperators             = 126

	OpAssert          = 127
	OpTest            = 128
	OpPanic           = 129
	OpAppend          = 130
	OpBoolOr          = 131
	OpBoolAnd         = 132
	OpBoolNot         = 133
	EndOfNamedOpcodes = 134

	// OpLibraryCall calls function CXFunction.LibraryFunctionCode of system
	// library CXFunction.LibraryCode, see library-table.go.
	OpLibraryCall = 795

	// OpFunctionValueCall calls the function whose CXFunctionGid its first
	// input holds with the other inputs, f(x) for a variable f of a
	// function type, skycoin-cx#895. Like OpLibraryCall it has no row.
	OpFunctionValueCall = 1042

	// The cipher library, decision D119. Each function is its own opcode,
	// run only when the run enables the library, see OpcodeLibraryOf.
	OpcodeCipherHashOfBytes            = 796
	OpcodeCipherHashStateNew           = 797
	OpcodeCipherHashStateWrite         = 798
	OpcodeCipherHashStateSum           = 799
	OpcodeCipherHashStateRelease       = 800
	OpcodeCipherSignatureVerify        = 801
	OpcodeCipherSignatureRecoverPubKey = 802
	OpcodeCipherSignatureSign          = 803
	OpcodeCipherKeyPairGenerate        = 804

	// The Noise handshake primitives of the cipher library, skycoin-cx#643.
	OpcodeCipherSha256OfBytes                   = 984
	OpcodeCipherHmacSha256OfBytes               = 985
	OpcodeCipherChaCha20Poly1305Seal            = 986
	OpcodeCipherChaCha20Poly1305Open            = 987
	OpcodeCipherPubKeyOfSecKey                  = 988
	OpcodeCipherEcdhSharedSecret                = 989
	OpcodeCipherMlKem768KeyPairGenerate         = 990
	OpcodeCipherMlKem768EncapsulationKeyOfSeed  = 991
	OpcodeCipherMlKem768Encapsulate             = 992
	OpcodeCipherMlKem768EncapsulateDerandomized = 993
	OpcodeCipherMlKem768Decapsulate             = 994

	// The net library, decision D119.
	OpcodeNetUpdate         = 805
	OpcodeNetReadyCount     = 806
	OpcodeNetReadyNext      = 807
	OpcodeNetClock          = 808
	OpcodeNetRead           = 809
	OpcodeNetWrite          = 810
	OpcodeNetClose          = 811
	OpcodeNetTimeoutSet     = 812
	OpcodeNetTCPListen      = 813
	OpcodeNetTCPDial        = 814
	OpcodeNetUDPListen      = 815
	OpcodeNetUDPDial        = 816
	OpcodeNetUDPReadFrom    = 817
	OpcodeNetUDPWriteTo     = 818
	OpcodeNetUDPPeerResolve = 819
	OpcodeNetWriteWaitSet   = 1043
	OpcodeNetReadPauseSet   = 1044

	// The commands of the host ABI, docs/CxHostAbi.md. Those of the library
	// cx-host-abi come first, the others belong to file, clock and random.
	OpcodeHostAbiFirst       = 1045
	OpcodeHostAbiLibraryLast = 1052
	OpcodeHostAbiLast        = 1065

	// The file library, decision D119.
	OpcodeFileGetWorkingDirectory = 820
	OpcodeFileLogFile             = 821
	OpcodeFileOpen                = 822
	OpcodeFileCreate              = 823
	OpcodeFileClose               = 824
	OpcodeFileSeek                = 825
	OpcodeFileReadStr             = 826
	OpcodeFileReadF64             = 827
	OpcodeFileReadF32             = 828
	OpcodeFileReadUI64            = 829
	OpcodeFileReadUI32            = 830
	OpcodeFileReadUI16            = 831
	OpcodeFileReadUI8             = 832
	OpcodeFileReadI64             = 833
	OpcodeFileReadI32             = 834
	OpcodeFileReadI16             = 835
	OpcodeFileReadI8              = 836
	OpcodeFileReadBOOL            = 837
	OpcodeFileReadF64Slice        = 838
	OpcodeFileReadF32Slice        = 839
	OpcodeFileReadUI64Slice       = 840
	OpcodeFileReadUI32Slice       = 841
	OpcodeFileReadUI16Slice       = 842
	OpcodeFileReadUI8Slice        = 843
	OpcodeFileReadI64Slice        = 844
	OpcodeFileReadI32Slice        = 845
	OpcodeFileReadI16Slice        = 846
	OpcodeFileReadI8Slice         = 847
	OpcodeFileReadAllText         = 848
	OpcodeFileWriteStr            = 849
	OpcodeFileWriteF64            = 850
	OpcodeFileWriteF32            = 851
	OpcodeFileWriteUI64           = 852
	OpcodeFileWriteUI32           = 853
	OpcodeFileWriteUI16           = 854
	OpcodeFileWriteUI8            = 855
	OpcodeFileWriteI64            = 856
	OpcodeFileWriteI32            = 857
	OpcodeFileWriteI16            = 858
	OpcodeFileWriteI8             = 859
	OpcodeFileWriteBOOL           = 860
	OpcodeFileWriteF64Slice       = 861
	OpcodeFileWriteF32Slice       = 862
	OpcodeFileWriteUI64Slice      = 863
	OpcodeFileWriteUI32Slice      = 864
	OpcodeFileWriteUI16Slice      = 865
	OpcodeFileWriteUI8Slice       = 866
	OpcodeFileWriteI64Slice       = 867
	OpcodeFileWriteI32Slice       = 868
	OpcodeFileWriteI16Slice       = 869
	OpcodeFileWriteI8Slice        = 870
	OpcodeFileStartCPUProfile     = 871
	OpcodeFileStopCPUProfile      = 872
	OpcodeFileOpenReadWrite       = 873
	OpcodeFileSync                = 874
	OpcodeFileRemove              = 875
	OpcodeFileDirectoryCreate     = 975
	OpcodeFileDirectoryRemove     = 976
	OpcodeFileDirectoryList       = 977

	// The opcodes of the osproc library, decisions D119 and D170. osproc.Run
	// stays a LibraryCall function of the library.
	OpcodeOsprocRunOutputSplit          = 978
	OpcodeOsprocRunStart                = 979
	OpcodeOsprocRunPoll                 = 980
	OpcodeOsprocRunKill                 = 981
	OpcodeOsprocRunWait                 = 982
	OpcodeOsprocEnvironmentVariableRead = 983

	// The terminal library, decision D142.
	OpcodeTerminalArgCount         = 876
	OpcodeTerminalArgRead          = 877
	OpcodeTerminalInputLineRead    = 878
	OpcodeTerminalSizeGet          = 1007
	OpcodeTerminalClear            = 1008
	OpcodeTerminalCursorMove       = 1009
	OpcodeTerminalCursorVisibleSet = 1010
	OpcodeTerminalStyleSet         = 1011
	OpcodeTerminalRawSet           = 1012
	OpcodeTerminalKeyRead          = 1013

	// The flush of the output modes, decision D142.
	OpcodeOutputFlush = 879

	// The reflect library, decision D150.
	OpcodeReflectCxTypeOfValueGet              = 880
	OpcodeReflectCxTypeKindGet                 = 881
	OpcodeReflectCxTypeNameGet                 = 882
	OpcodeReflectCxTypeSizeInBytesGet          = 883
	OpcodeReflectCxTypeAlignmentInBytesGet     = 884
	OpcodeReflectCxStructFieldCountGet         = 885
	OpcodeReflectCxStructFieldNameGet          = 886
	OpcodeReflectCxStructFieldTypeGet          = 887
	OpcodeReflectCxStructFieldOffsetInBytesGet = 888
	OpcodeReflectCxStructFieldOrdinalByNameGet = 889
	OpcodeReflectCxStructFieldValueRead        = 890
	OpcodeReflectCxStructFieldValueWrite       = 891
	OpcodeReflectCxStructMethodCountGet        = 892
	OpcodeReflectCxStructMethodNameGet         = 893
	OpcodeReflectCxStructMethodFunctionGet     = 894
	OpcodeReflectCxArrayLengthGet              = 895
	OpcodeReflectCxArrayElementTypeGet         = 896
	OpcodeReflectCxSliceElementTypeGet         = 897
	OpcodeReflectCxPointerElementTypeGet       = 898
	OpcodeReflectCxFunctionNameGet             = 899
	OpcodeReflectCxFunctionInputCountGet       = 900
	OpcodeReflectCxFunctionInputTypeGet        = 901
	OpcodeReflectCxFunctionOutputCountGet      = 902
	OpcodeReflectCxFunctionOutputTypeGet       = 903
	OpcodeReflectCxStringPoolTextRead          = 904

	// The serialize library, decision D150.
	OpcodeSerializeCxSerializeEncodedSizeInBytesGet = 905
	OpcodeSerializeCxSerializeValueEncode           = 906
	OpcodeSerializeCxSerializeValueDecode           = 907

	// The meta library, decision D151.
	OpcodeMetaCxStructDefinitionBegin          = 908
	OpcodeMetaCxStructDefinitionFieldAppend    = 909
	OpcodeMetaCxStructDefinitionMethodAppend   = 910
	OpcodeMetaCxStructDefinitionFinish         = 911
	OpcodeMetaCxArrayTypeCreate                = 912
	OpcodeMetaCxSliceTypeCreate                = 913
	OpcodeMetaCxPointerTypeCreate              = 914
	OpcodeMetaCxFunctionDefinitionBegin        = 915
	OpcodeMetaCxFunctionDefinitionInputAppend  = 916
	OpcodeMetaCxFunctionDefinitionOutputAppend = 917
	OpcodeMetaCxFunctionDefinitionFinish       = 918
	OpcodeMetaCxPackageDefinitionBegin         = 919
	OpcodeMetaCxPackageDefinitionFinish        = 920
	OpcodeMetaCxPackageDefinitionNameGet       = 921
	OpcodeMetaCxStringPoolTextAppend           = 922

	// The cxir library, decision D153.
	OpcodeCxirCxProgramImageCurrentGet             = 923
	OpcodeCxirCxProgramImageCreate                 = 924
	OpcodeCxirCxProgramImageFunctionCountGet       = 925
	OpcodeCxirCxProgramImageEntryMainFunctionGet   = 926
	OpcodeCxirCxProgramImageEntryInitFunctionGet   = 927
	OpcodeCxirCxProgramImageStackSizeInBytesGet    = 928
	OpcodeCxirCxProgramImageDataStartGet           = 929
	OpcodeCxirCxProgramImageDataRead               = 930
	OpcodeCxirCxProgramImageDataWrite              = 931
	OpcodeCxirCxProgramImageFileEncode             = 932
	OpcodeCxirCxProgramImageFileDecode             = 933
	OpcodeCxirCxProgramImageRun                    = 934
	OpcodeCxirCxProgramFunctionNameGet             = 935
	OpcodeCxirCxProgramFunctionFrameSizeInBytesGet = 936
	OpcodeCxirCxProgramFunctionInputCountGet       = 937
	OpcodeCxirCxProgramFunctionInputSlotRead       = 938
	OpcodeCxirCxProgramFunctionOutputCountGet      = 939
	OpcodeCxirCxProgramFunctionOutputSlotRead      = 940
	OpcodeCxirCxProgramFunctionLocalCountGet       = 941
	OpcodeCxirCxProgramFunctionLocalRead           = 942
	OpcodeCxirCxProgramFunctionAppend              = 943
	OpcodeCxirCxProgramFunctionInstructionCountGet = 944
	OpcodeCxirCxProgramFunctionInstructionRead     = 945
	OpcodeCxirCxProgramFunctionInstructionWrite    = 946
	OpcodeCxirCxProgramFunctionInstructionAppend   = 947
	OpcodeCxirCxOpcodeNameGet                      = 948
	OpcodeCxirCxOpcodeByNameGet                    = 949
	OpcodeCxirCxOpcodeLibraryRequiredGet           = 950
	OpcodeCxirCxSourceLineAtProgramCounterRead     = 951
	OpcodeCxirCxSourceFileNameGet                  = 952
	OpcodeCxirCxProgramImageEntryMainFunctionSet   = 953
	OpcodeCxirCxProgramLocalNameGet                = 954
	OpcodeCxirCxStringPoolTextAppend               = 955
	OpcodeCxirCxStringPoolTextRead                 = 956
	OpcodeCxirCxProgramImageRelease                = 957

	// The compiler library, decision D152.
	OpcodeCompilerCxCompilerSourceFileAppend   = 958
	OpcodeCompilerCxCompilerSourceParse        = 959
	OpcodeCompilerCxCompilerProgramTypeCheck   = 960
	OpcodeCompilerCxCompilerProgramLower       = 961
	OpcodeCompilerCxCompilerProgramCompile     = 962
	OpcodeCompilerCxCompilerErrorCountGet      = 963
	OpcodeCompilerCxCompilerErrorMessageRead   = 964
	OpcodeCompilerCxCompilerErrorSourceLineGet = 965
	OpcodeCompilerCxAstPackageCountGet         = 966
	OpcodeCompilerCxAstPackageNameGet          = 967
	OpcodeCompilerCxAstPackageFunctionCountGet = 968
	OpcodeCompilerCxAstPackageFunctionGet      = 969
	OpcodeCompilerCxAstPackageStructCountGet   = 970
	OpcodeCompilerCxAstPackageStructGet        = 971
	OpcodeCompilerCxAstPackageGlobalCountGet   = 972
	OpcodeCompilerCxAstPackageGlobalNameGet    = 973
	OpcodeCompilerCxCompilerAstRelease         = 974

	// The slice built-ins after append, which the compiler checks by number.
	OpResize = 210
	OpInsert = 211
	OpRemove = 212
	OpCopy   = 213
)

// The conversion opcodes, i8.str to f64.f32, lie strictly between these.
// nolint golint
const (
	StartParseOps = 220
	EndParseOps   = 321
)

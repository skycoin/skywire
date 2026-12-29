package opcodetable

// Opcode lifecycle events in version order, see opcode-lifecycle-table.go for the conventions.
//
// version     event         number name (a rename lists the old name, then the new)
// 0000000000  assigned      every row of OpcodeLifecycleTable with version added 0
// 2611200001  assigned      586 str.equal_by_value
// 2611200001  assigned      587 str.equal_by_pointer
// 2611200001  assigned      588 str.compare_by_value
// 2611200001  assigned      589 ptr.eq
// 2611200001  assigned      590 ptr.uneq
// 2611200001  deprecated    559 str.eq
// 2611200001  deprecated    560 str.uneq
// 2611200001  deprecated    582 str.lt
// 2611200001  deprecated    583 str.lteq
// 2611200001  deprecated    584 str.gt
// 2611200001  deprecated    585 str.gteq
// 2611200002  assigned      792 string.ByteLength
// 2611200002  assigned      793 string.BytesOfString
// 2611200002  assigned      794 string.StringOfBytes
// 2611200002  renamed       561 str.concat string.Concatenation
// 2611200002  renamed       562 str.i8 string.ParseDecimalI8
// 2611200002  renamed       563 str.i16 string.ParseDecimalI16
// 2611200002  renamed       564 str.i32 string.ParseDecimalI32
// 2611200002  renamed       565 str.i64 string.ParseDecimalI64
// 2611200002  renamed       566 str.ui8 string.ParseDecimalUI8
// 2611200002  renamed       567 str.ui16 string.ParseDecimalUI16
// 2611200002  renamed       568 str.ui32 string.ParseDecimalUI32
// 2611200002  renamed       569 str.ui64 string.ParseDecimalUI64
// 2611200002  renamed       570 str.f32 string.ParseFloatF32
// 2611200002  renamed       571 str.f64 string.ParseFloatF64
// 2611200002  renamed       572 str.print string.PrintLine
// 2611200002  renamed       573 str.substr string.SubstringByByteRange
// 2611200002  renamed       574 str.index string.ByteIndexOfFirstSubstring
// 2611200002  renamed       575 str.lastindex string.ByteIndexOfLastSubstring
// 2611200002  renamed       576 str.trimspace string.TrimSurroundingWhitespace
// 2611200002  renamed       586 str.equal_by_value string.EqualityByByteValue
// 2611200002  renamed       587 str.equal_by_pointer string.EqualityByHeapPointer
// 2611200002  renamed       588 str.compare_by_value string.OrderingByByteValue
// 2611200002  renamed       756 glfw.func_i32_i32 glfw.RegisterCallbackI32I32
// 2611200002  renamed       757 glfw.call_i32_i32 glfw.InvokeCallbackI32I32
// 2611230001  assigned      795 LibraryCall
// 2611230001  deprecated    138 os.GetWorkingDirectory
// 2611230001  deprecated    139 os.LogFile
// 2611230001  deprecated    140 os.Open
// 2611230001  deprecated    141 os.Create
// 2611230001  deprecated    142 os.Close
// 2611230001  deprecated    143 os.Seek
// 2611230001  deprecated    144 os.ReadStr
// 2611230001  deprecated    145 os.ReadF64
// 2611230001  deprecated    146 os.ReadF32
// 2611230001  deprecated    147 os.ReadUI64
// 2611230001  deprecated    148 os.ReadUI32
// 2611230001  deprecated    149 os.ReadUI16
// 2611230001  deprecated    150 os.ReadUI8
// 2611230001  deprecated    151 os.ReadI64
// 2611230001  deprecated    152 os.ReadI32
// 2611230001  deprecated    153 os.ReadI16
// 2611230001  deprecated    154 os.ReadI8
// 2611230001  deprecated    155 os.ReadBOOL
// 2611230001  deprecated    156 os.ReadF64Slice
// 2611230001  deprecated    157 os.ReadF32Slice
// 2611230001  deprecated    158 os.ReadUI64Slice
// 2611230001  deprecated    159 os.ReadUI32Slice
// 2611230001  deprecated    160 os.ReadUI16Slice
// 2611230001  deprecated    161 os.ReadUI8Slice
// 2611230001  deprecated    162 os.ReadI64Slice
// 2611230001  deprecated    163 os.ReadI32Slice
// 2611230001  deprecated    164 os.ReadI16Slice
// 2611230001  deprecated    165 os.ReadI8Slice
// 2611230001  deprecated    166 os.ReadAllText
// 2611230001  deprecated    167 os.WriteStr
// 2611230001  deprecated    168 os.WriteF64
// 2611230001  deprecated    169 os.WriteF32
// 2611230001  deprecated    170 os.WriteUI64
// 2611230001  deprecated    171 os.WriteUI32
// 2611230001  deprecated    172 os.WriteUI16
// 2611230001  deprecated    173 os.WriteUI8
// 2611230001  deprecated    174 os.WriteI64
// 2611230001  deprecated    175 os.WriteI32
// 2611230001  deprecated    176 os.WriteI16
// 2611230001  deprecated    177 os.WriteI8
// 2611230001  deprecated    178 os.WriteBOOL
// 2611230001  deprecated    179 os.WriteF64Slice
// 2611230001  deprecated    180 os.WriteF32Slice
// 2611230001  deprecated    181 os.WriteUI64Slice
// 2611230001  deprecated    182 os.WriteUI32Slice
// 2611230001  deprecated    183 os.WriteUI16Slice
// 2611230001  deprecated    184 os.WriteUI8Slice
// 2611230001  deprecated    185 os.WriteI64Slice
// 2611230001  deprecated    186 os.WriteI32Slice
// 2611230001  deprecated    187 os.WriteI16Slice
// 2611230001  deprecated    188 os.WriteI8Slice
// 2611230001  deprecated    189 os.Run
// 2611230001  deprecated    191 json.Open
// 2611230001  deprecated    192 json.Close
// 2611230001  deprecated    193 json.More
// 2611230001  deprecated    194 json.Next
// 2611230001  deprecated    195 json.Type
// 2611230001  deprecated    196 json.Delim
// 2611230001  deprecated    197 json.Bool
// 2611230001  deprecated    198 json.Float64
// 2611230001  deprecated    199 json.Int64
// 2611230001  deprecated    200 json.Str
// 2611230001  deprecated    201 StartCPUProfile
// 2611230001  deprecated    202 StopCPUProfile
// 2611230001  deprecated    206 tcp.Dial
// 2611230001  deprecated    207 tcp.Listen
// 2611230001  deprecated    208 tcp.Accept
// 2611230001  deprecated    209 tcp.Close
// 2611240001  deprecated    592 gl.Destroy
// 2611240001  deprecated    593 gl.Strs
// 2611240001  deprecated    594 gl.Free
// 2611240003  deprecated    134 cipher.GenerateKeyPair
// 2611250002  deprecated    580 aff.print
// 2611250002  deprecated    581 aff.query
// 2611250003  assigned      796 cipher.HashOfBytes
// 2611250003  assigned      797 cipher.HashStateNew
// 2611250003  assigned      798 cipher.HashStateWrite
// 2611250003  assigned      799 cipher.HashStateSum
// 2611250003  assigned      800 cipher.HashStateRelease
// 2611250003  assigned      801 cipher.SignatureVerify
// 2611250003  assigned      802 cipher.SignatureRecoverPubKey
// 2611250003  assigned      803 cipher.SignatureSign
// 2611250003  assigned      804 cipher.KeyPairGenerate
// 2611250004  assigned      805 net.Update
// 2611250004  assigned      806 net.ReadyCount
// 2611250004  assigned      807 net.ReadyNext
// 2611250004  assigned      808 net.Clock
// 2611250004  assigned      809 net.Read
// 2611250004  assigned      810 net.Write
// 2611250004  assigned      811 net.Close
// 2611250004  assigned      812 net.TimeoutSet
// 2611250004  assigned      813 net.TCPListen
// 2611250004  assigned      814 net.TCPDial
// 2611250004  assigned      815 net.UDPListen
// 2611250004  assigned      816 net.UDPDial
// 2611250004  assigned      817 net.UDPReadFrom
// 2611250004  assigned      818 net.UDPWriteTo
// 2611250004  assigned      819 net.UDPPeerResolve
// 2611250005  assigned      820 os.GetWorkingDirectory
// 2611250005  assigned      821 os.LogFile
// 2611250005  assigned      822 os.Open
// 2611250005  assigned      823 os.Create
// 2611250005  assigned      824 os.Close
// 2611250005  assigned      825 os.Seek
// 2611250005  assigned      826 os.ReadStr
// 2611250005  assigned      827 os.ReadF64
// 2611250005  assigned      828 os.ReadF32
// 2611250005  assigned      829 os.ReadUI64
// 2611250005  assigned      830 os.ReadUI32
// 2611250005  assigned      831 os.ReadUI16
// 2611250005  assigned      832 os.ReadUI8
// 2611250005  assigned      833 os.ReadI64
// 2611250005  assigned      834 os.ReadI32
// 2611250005  assigned      835 os.ReadI16
// 2611250005  assigned      836 os.ReadI8
// 2611250005  assigned      837 os.ReadBOOL
// 2611250005  assigned      838 os.ReadF64Slice
// 2611250005  assigned      839 os.ReadF32Slice
// 2611250005  assigned      840 os.ReadUI64Slice
// 2611250005  assigned      841 os.ReadUI32Slice
// 2611250005  assigned      842 os.ReadUI16Slice
// 2611250005  assigned      843 os.ReadUI8Slice
// 2611250005  assigned      844 os.ReadI64Slice
// 2611250005  assigned      845 os.ReadI32Slice
// 2611250005  assigned      846 os.ReadI16Slice
// 2611250005  assigned      847 os.ReadI8Slice
// 2611250005  assigned      848 os.ReadAllText
// 2611250005  assigned      849 os.WriteStr
// 2611250005  assigned      850 os.WriteF64
// 2611250005  assigned      851 os.WriteF32
// 2611250005  assigned      852 os.WriteUI64
// 2611250005  assigned      853 os.WriteUI32
// 2611250005  assigned      854 os.WriteUI16
// 2611250005  assigned      855 os.WriteUI8
// 2611250005  assigned      856 os.WriteI64
// 2611250005  assigned      857 os.WriteI32
// 2611250005  assigned      858 os.WriteI16
// 2611250005  assigned      859 os.WriteI8
// 2611250005  assigned      860 os.WriteBOOL
// 2611250005  assigned      861 os.WriteF64Slice
// 2611250005  assigned      862 os.WriteF32Slice
// 2611250005  assigned      863 os.WriteUI64Slice
// 2611250005  assigned      864 os.WriteUI32Slice
// 2611250005  assigned      865 os.WriteUI16Slice
// 2611250005  assigned      866 os.WriteUI8Slice
// 2611250005  assigned      867 os.WriteI64Slice
// 2611250005  assigned      868 os.WriteI32Slice
// 2611250005  assigned      869 os.WriteI16Slice
// 2611250005  assigned      870 os.WriteI8Slice
// 2611250005  assigned      871 StartCPUProfile
// 2611250005  assigned      872 StopCPUProfile
// 2611250005  assigned      873 os.OpenReadWrite
// 2611250005  assigned      874 os.Sync
// 2611250005  assigned      875 os.Remove
// 2611270001  assigned      876 os.ArgCount
// 2611270001  assigned      877 os.ArgRead
// 2611270001  assigned      878 os.InputLineRead
// 2611270002  assigned      879 os.OutputFlush
// 2611280001  assigned      880 reflect.CxTypeOfValueGet
// 2611280001  assigned      881 reflect.CxTypeKindGet
// 2611280001  assigned      882 reflect.CxTypeNameGet
// 2611280001  assigned      883 reflect.CxTypeSizeInBytesGet
// 2611280001  assigned      884 reflect.CxTypeAlignmentInBytesGet
// 2611280001  assigned      885 reflect.CxStructFieldCountGet
// 2611280001  assigned      886 reflect.CxStructFieldNameGet
// 2611280001  assigned      887 reflect.CxStructFieldTypeGet
// 2611280001  assigned      888 reflect.CxStructFieldOffsetInBytesGet
// 2611280001  assigned      889 reflect.CxStructFieldOrdinalByNameGet
// 2611280001  assigned      890 reflect.CxStructFieldValueRead
// 2611280001  assigned      891 reflect.CxStructFieldValueWrite
// 2611280001  assigned      892 reflect.CxStructMethodCountGet
// 2611280001  assigned      893 reflect.CxStructMethodNameGet
// 2611280001  assigned      894 reflect.CxStructMethodFunctionGet
// 2611280001  assigned      895 reflect.CxArrayLengthGet
// 2611280001  assigned      896 reflect.CxArrayElementTypeGet
// 2611280001  assigned      897 reflect.CxSliceElementTypeGet
// 2611280001  assigned      898 reflect.CxPointerElementTypeGet
// 2611280001  assigned      899 reflect.CxFunctionNameGet
// 2611280001  assigned      900 reflect.CxFunctionInputCountGet
// 2611280001  assigned      901 reflect.CxFunctionInputTypeGet
// 2611280001  assigned      902 reflect.CxFunctionOutputCountGet
// 2611280001  assigned      903 reflect.CxFunctionOutputTypeGet
// 2611280001  assigned      904 reflect.CxStringPoolTextRead
// 2611280002  assigned      905 serialize.CxSerializeEncodedSizeInBytesGet
// 2611280002  assigned      906 serialize.CxSerializeValueEncode
// 2611280002  assigned      907 serialize.CxSerializeValueDecode
// 2611280003  assigned      908 meta.CxStructDefinitionBegin
// 2611280003  assigned      909 meta.CxStructDefinitionFieldAppend
// 2611280003  assigned      910 meta.CxStructDefinitionMethodAppend
// 2611280003  assigned      911 meta.CxStructDefinitionFinish
// 2611280003  assigned      912 meta.CxArrayTypeCreate
// 2611280003  assigned      913 meta.CxSliceTypeCreate
// 2611280003  assigned      914 meta.CxPointerTypeCreate
// 2611280003  assigned      915 meta.CxFunctionDefinitionBegin
// 2611280003  assigned      916 meta.CxFunctionDefinitionInputAppend
// 2611280003  assigned      917 meta.CxFunctionDefinitionOutputAppend
// 2611280003  assigned      918 meta.CxFunctionDefinitionFinish
// 2611280003  assigned      919 meta.CxPackageDefinitionBegin
// 2611280003  assigned      920 meta.CxPackageDefinitionFinish
// 2611280003  assigned      921 meta.CxPackageDefinitionNameGet
// 2611280003  assigned      922 meta.CxStringPoolTextAppend
// 2611280004  assigned      923 cxir.CxProgramImageCurrentGet
// 2611280004  assigned      924 cxir.CxProgramImageCreate
// 2611280004  assigned      925 cxir.CxProgramImageFunctionCountGet
// 2611280004  assigned      926 cxir.CxProgramImageEntryMainFunctionGet
// 2611280004  assigned      927 cxir.CxProgramImageEntryInitFunctionGet
// 2611280004  assigned      928 cxir.CxProgramImageStackSizeInBytesGet
// 2611280004  assigned      929 cxir.CxProgramImageDataStartGet
// 2611280004  assigned      930 cxir.CxProgramImageDataRead
// 2611280004  assigned      931 cxir.CxProgramImageDataWrite
// 2611280004  assigned      932 cxir.CxProgramImageFileEncode
// 2611280004  assigned      933 cxir.CxProgramImageFileDecode
// 2611280004  assigned      934 cxir.CxProgramImageRun
// 2611280004  assigned      935 cxir.CxProgramFunctionNameGet
// 2611280004  assigned      936 cxir.CxProgramFunctionFrameSizeInBytesGet
// 2611280004  assigned      937 cxir.CxProgramFunctionInputCountGet
// 2611280004  assigned      938 cxir.CxProgramFunctionInputSlotRead
// 2611280004  assigned      939 cxir.CxProgramFunctionOutputCountGet
// 2611280004  assigned      940 cxir.CxProgramFunctionOutputSlotRead
// 2611280004  assigned      941 cxir.CxProgramFunctionLocalCountGet
// 2611280004  assigned      942 cxir.CxProgramFunctionLocalRead
// 2611280004  assigned      943 cxir.CxProgramFunctionAppend
// 2611280004  assigned      944 cxir.CxProgramFunctionInstructionCountGet
// 2611280004  assigned      945 cxir.CxProgramFunctionInstructionRead
// 2611280004  assigned      946 cxir.CxProgramFunctionInstructionWrite
// 2611280004  assigned      947 cxir.CxProgramFunctionInstructionAppend
// 2611280004  assigned      948 cxir.CxOpcodeNameGet
// 2611280004  assigned      949 cxir.CxOpcodeByNameGet
// 2611280004  assigned      950 cxir.CxOpcodeLibraryRequiredGet
// 2611280004  assigned      951 cxir.CxSourceLineAtProgramCounterRead
// 2611280004  assigned      952 cxir.CxSourceFileNameGet
// 2611280004  assigned      953 cxir.CxProgramImageEntryMainFunctionSet
// 2611280004  assigned      954 cxir.CxProgramLocalNameGet
// 2611280004  assigned      955 cxir.CxStringPoolTextAppend
// 2611280004  assigned      956 cxir.CxStringPoolTextRead
// 2611280005  assigned      957 cxir.CxProgramImageRelease
// 2611280005  assigned      958 compiler.CxCompilerSourceFileAppend
// 2611280005  assigned      959 compiler.CxCompilerSourceParse
// 2611280005  assigned      960 compiler.CxCompilerProgramTypeCheck
// 2611280005  assigned      961 compiler.CxCompilerProgramLower
// 2611280005  assigned      962 compiler.CxCompilerProgramCompile
// 2611280005  assigned      963 compiler.CxCompilerErrorCountGet
// 2611280005  assigned      964 compiler.CxCompilerErrorMessageRead
// 2611280005  assigned      965 compiler.CxCompilerErrorSourceLineGet
// 2611280005  assigned      966 compiler.CxAstPackageCountGet
// 2611280005  assigned      967 compiler.CxAstPackageNameGet
// 2611280005  assigned      968 compiler.CxAstPackageFunctionCountGet
// 2611280005  assigned      969 compiler.CxAstPackageFunctionGet
// 2611280005  assigned      970 compiler.CxAstPackageStructCountGet
// 2611280005  assigned      971 compiler.CxAstPackageStructGet
// 2611280005  assigned      972 compiler.CxAstPackageGlobalCountGet
// 2611280005  assigned      973 compiler.CxAstPackageGlobalNameGet
// 2611280005  assigned      974 compiler.CxCompilerAstRelease
// 2611290001  assigned      975 os.DirectoryCreate
// 2611290001  assigned      976 os.DirectoryRemove
// 2611290001  assigned      977 os.DirectoryList
// 2611290002  assigned      978 os.RunOutputSplit
// 2611290002  assigned      979 os.RunStart
// 2611290002  assigned      980 os.RunPoll
// 2611290002  assigned      981 os.RunKill
// 2611290002  assigned      982 os.RunWait
// 2611290002  assigned      983 os.EnvironmentVariableRead
// 2611290003  renamed       978 os.RunOutputSplit osproc.RunOutputSplit
// 2611290003  renamed       979 os.RunStart osproc.RunStart
// 2611290003  renamed       980 os.RunPoll osproc.RunPoll
// 2611290003  renamed       981 os.RunKill osproc.RunKill
// 2611290003  renamed       982 os.RunWait osproc.RunWait
// 2611290003  renamed       983 os.EnvironmentVariableRead osproc.EnvironmentVariableRead
// 2611290004  assigned      984 cipher.Sha256OfBytes
// 2611290004  assigned      985 cipher.HmacSha256OfBytes
// 2611290004  assigned      986 cipher.ChaCha20Poly1305Seal
// 2611290004  assigned      987 cipher.ChaCha20Poly1305Open
// 2611290004  assigned      988 cipher.PubKeyOfSecKey
// 2611290004  assigned      989 cipher.EcdhSharedSecret
// 2611290004  assigned      990 cipher.MlKem768KeyPairGenerate
// 2611290004  assigned      991 cipher.MlKem768EncapsulationKeyOfSeed
// 2611290004  assigned      992 cipher.MlKem768Encapsulate
// 2611290004  assigned      993 cipher.MlKem768EncapsulateDerandomized
// 2611290004  assigned      994 cipher.MlKem768Decapsulate
// 2611300002  assigned     1000 ui16.bitnot
// 2611300002  assigned     1001 ui32.bitnot
// 2611300002  assigned     1002 ui64.bitnot
// 2611300002  assigned       85 bitnot
// 2611300002  assigned      995 i8.bitnot
// 2611300002  assigned      996 i16.bitnot
// 2611300002  assigned      997 i32.bitnot
// 2611300002  assigned      998 i64.bitnot
// 2611300002  assigned      999 ui8.bitnot
// 2611300003  assigned     1003 f64.Bits
// 2611300003  assigned     1004 f64.OfBits
// 2611300003  assigned     1005 f32.Bits
// 2611300003  assigned     1006 f32.OfBits
// 2612010001  assigned     1007 os.TerminalSizeGet
// 2612010001  assigned     1008 os.TerminalClear
// 2612010001  assigned     1009 os.TerminalCursorMove
// 2612010001  assigned     1010 os.TerminalCursorVisibleSet
// 2612010001  assigned     1011 os.TerminalStyleSet
// 2612010001  assigned     1012 os.TerminalRawSet
// 2612010001  assigned     1013 os.TerminalKeyRead
// 2612180001  assigned     1014 f32.exp
// 2612180001  assigned     1015 f32.tan
// 2612180001  assigned     1016 f32.atan
// 2612180001  assigned     1017 f32.atan2
// 2612180001  assigned     1018 f32.tanh
// 2612180001  assigned     1019 f32.floor
// 2612180001  assigned     1020 f64.exp
// 2612180001  assigned     1021 f64.tan
// 2612180001  assigned     1022 f64.atan
// 2612180001  assigned     1023 f64.atan2
// 2612180001  assigned     1024 f64.tanh
// 2612180001  assigned     1025 f64.floor
// 2612180002  assigned     1026 glfw.SetScrollCallback
// 2612180003  assigned     1027 gl.DrawArraysInstanced
// 2612180003  assigned     1028 gl.VertexAttribDivisor
// 2612180004  assigned     1029 gl.DisableVertexAttribArray
// 2612180004  assigned     1030 gl.DisableClientState
// 2612180004  assigned     1031 gl.VertexAttrib4f
// 2612190001  assigned     1032 gl.GetExtension
// 2612190001  assigned     1033 gl.ReadPixels
// 2612190001  assigned     1034 gl.GetBufferSubData
// 2612190001  assigned     1035 gl.TransformFeedbackVaryings
// 2612190001  assigned     1036 gl.BindBufferBase
// 2612190001  assigned     1037 gl.BeginTransformFeedback
// 2612190001  assigned     1038 gl.EndTransformFeedback
// 2612190001  assigned     1039 gl.GenTransformFeedbacks
// 2612190001  assigned     1040 gl.BindTransformFeedback
// 2612190001  assigned     1041 gl.DeleteTransformFeedbacks
// 2612190002  assigned     1042 FunctionValueCall
// 2612230001  assigned     1043 net.WriteWaitSet
// 2612230001  assigned     1044 net.ReadPauseSet
// 2612280001  assigned     1045 cx-host-abi.test_sum-product
// 2612280001  assigned     1046 cx-host-abi.string_create
// 2612280001  assigned     1047 cx-host-abi.string_reference-remove
// 2612280001  assigned     1048 cx-host-abi.buffer_create
// 2612280001  assigned     1049 cx-host-abi.buffer_reference-add
// 2612280001  assigned     1050 cx-host-abi.buffer_reference-remove
// 2612280001  assigned     1051 cx-host-abi.buffer_bytes-write
// 2612280001  assigned     1052 cx-host-abi.buffer_bytes-read
// 2612280002  assigned     1053 cx-host-abi.file_open-read
// 2612280002  assigned     1054 cx-host-abi.file_open-write
// 2612280002  assigned     1055 cx-host-abi.file_open-append
// 2612280002  assigned     1056 cx-host-abi.file_create
// 2612280002  assigned     1057 cx-host-abi.file_close
// 2612280002  assigned     1058 cx-host-abi.file_bytes-read
// 2612280002  assigned     1059 cx-host-abi.file_bytes-write
// 2612280002  assigned     1060 cx-host-abi.file_size-read
// 2612280002  assigned     1061 cx-host-abi.file_remove
// 2612280003  assigned     1062 cx-host-abi.clock-monotonic_nanoseconds-read
// 2612280003  assigned     1063 cx-host-abi.random_i64-generate
// 2612280003  assigned     1064 cx-host-abi.clock-wall_nanoseconds-read
// 2612280004  assigned     1065 cx-host-abi.clock-monotonic_nanoseconds-wait
// 2711200001  reassignable  559 str.eq
// 2711200001  reassignable  560 str.uneq
// 2711200001  reassignable  582 str.lt
// 2711200001  reassignable  583 str.lteq
// 2711200001  reassignable  584 str.gt
// 2711200001  reassignable  585 str.gteq
// 2711230001  reassignable  138 os.GetWorkingDirectory
// 2711230001  reassignable  139 os.LogFile
// 2711230001  reassignable  140 os.Open
// 2711230001  reassignable  141 os.Create
// 2711230001  reassignable  142 os.Close
// 2711230001  reassignable  143 os.Seek
// 2711230001  reassignable  144 os.ReadStr
// 2711230001  reassignable  145 os.ReadF64
// 2711230001  reassignable  146 os.ReadF32
// 2711230001  reassignable  147 os.ReadUI64
// 2711230001  reassignable  148 os.ReadUI32
// 2711230001  reassignable  149 os.ReadUI16
// 2711230001  reassignable  150 os.ReadUI8
// 2711230001  reassignable  151 os.ReadI64
// 2711230001  reassignable  152 os.ReadI32
// 2711230001  reassignable  153 os.ReadI16
// 2711230001  reassignable  154 os.ReadI8
// 2711230001  reassignable  155 os.ReadBOOL
// 2711230001  reassignable  156 os.ReadF64Slice
// 2711230001  reassignable  157 os.ReadF32Slice
// 2711230001  reassignable  158 os.ReadUI64Slice
// 2711230001  reassignable  159 os.ReadUI32Slice
// 2711230001  reassignable  160 os.ReadUI16Slice
// 2711230001  reassignable  161 os.ReadUI8Slice
// 2711230001  reassignable  162 os.ReadI64Slice
// 2711230001  reassignable  163 os.ReadI32Slice
// 2711230001  reassignable  164 os.ReadI16Slice
// 2711230001  reassignable  165 os.ReadI8Slice
// 2711230001  reassignable  166 os.ReadAllText
// 2711230001  reassignable  167 os.WriteStr
// 2711230001  reassignable  168 os.WriteF64
// 2711230001  reassignable  169 os.WriteF32
// 2711230001  reassignable  170 os.WriteUI64
// 2711230001  reassignable  171 os.WriteUI32
// 2711230001  reassignable  172 os.WriteUI16
// 2711230001  reassignable  173 os.WriteUI8
// 2711230001  reassignable  174 os.WriteI64
// 2711230001  reassignable  175 os.WriteI32
// 2711230001  reassignable  176 os.WriteI16
// 2711230001  reassignable  177 os.WriteI8
// 2711230001  reassignable  178 os.WriteBOOL
// 2711230001  reassignable  179 os.WriteF64Slice
// 2711230001  reassignable  180 os.WriteF32Slice
// 2711230001  reassignable  181 os.WriteUI64Slice
// 2711230001  reassignable  182 os.WriteUI32Slice
// 2711230001  reassignable  183 os.WriteUI16Slice
// 2711230001  reassignable  184 os.WriteUI8Slice
// 2711230001  reassignable  185 os.WriteI64Slice
// 2711230001  reassignable  186 os.WriteI32Slice
// 2711230001  reassignable  187 os.WriteI16Slice
// 2711230001  reassignable  188 os.WriteI8Slice
// 2711230001  reassignable  189 os.Run
// 2711230001  reassignable  191 json.Open
// 2711230001  reassignable  192 json.Close
// 2711230001  reassignable  193 json.More
// 2711230001  reassignable  194 json.Next
// 2711230001  reassignable  195 json.Type
// 2711230001  reassignable  196 json.Delim
// 2711230001  reassignable  197 json.Bool
// 2711230001  reassignable  198 json.Float64
// 2711230001  reassignable  199 json.Int64
// 2711230001  reassignable  200 json.Str
// 2711230001  reassignable  201 StartCPUProfile
// 2711230001  reassignable  202 StopCPUProfile
// 2711230001  reassignable  206 tcp.Dial
// 2711230001  reassignable  207 tcp.Listen
// 2711230001  reassignable  208 tcp.Accept
// 2711230001  reassignable  209 tcp.Close
// 2711240001  reassignable  134 cipher.GenerateKeyPair
// 2711240001  reassignable  592 gl.Destroy
// 2711240001  reassignable  593 gl.Strs
// 2711240001  reassignable  594 gl.Free
// 2711250001  reassignable  580 aff.print
// 2711250001  reassignable  581 aff.query
//
// Interval format. A version is yymmddnnnn, so version / 100000000 is the
// year since 2000, the next two digits the month, the next two the day and
// the last four the release on that day. The reassignable version of a
// deprecation is the same month and day OpcodeReassignmentIntervalYears years
// later, release 0001. Deprecated 2611200001 (2026-11-20 release 0001) is
// reassignable from 2711200001 (2027-11-20 release 0001). A 29 February
// deprecation without a 29 February in the target year moves to 1 March.
// TestFunctionalOpcodeLifecycleHistoryMatchesTable fails when this list and the table
// differ.

// OpcodeReassignmentIntervalYears is how long a deprecated opcode number
// stays unassigned.
const OpcodeReassignmentIntervalYears = 1

// LanguageVersionReassignable returns the version from which an opcode number
// deprecated in version deprecated may be assigned again.
func LanguageVersionReassignable(deprecated int64) int64 {
	year, month, day := languageVersionDate(deprecated)
	return languageVersionFromDate(year+OpcodeReassignmentIntervalYears, month, day, 1)
}

// LanguageVersionValid reports whether version is a yymmddnnnn with a real
// date and a release number of at least 1.
func LanguageVersionValid(version int64) bool {
	year, month, day := languageVersionDate(version)
	release := version % 10000
	if version <= 0 || version > 9912319999 || release < 1 || month < 1 || month > 12 || day < 1 {
		return false
	}
	return day <= languageVersionDaysInMonth(year, month)
}

func languageVersionDate(version int64) (year, month, day int) {
	return int(version / 100000000), int(version / 1000000 % 100), int(version / 10000 % 100)
}

func languageVersionFromDate(year, month, day int, release int64) int64 {
	if day > languageVersionDaysInMonth(year, month) {
		month, day = month+1, 1
	}
	return int64(year)*100000000 + int64(month)*1000000 + int64(day)*10000 + release
}

func languageVersionDaysInMonth(year, month int) int {
	switch month {
	case 2:
		if (2000+year)%4 == 0 && ((2000+year)%100 != 0 || (2000+year)%400 == 0) {
			return 29
		}
		return 28
	case 4, 6, 9, 11:
		return 30
	}
	return 31
}

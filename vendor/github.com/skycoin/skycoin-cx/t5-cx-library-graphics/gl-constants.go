//go:build cxfx

package graphics

import (
	opcodetable "github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
)

// constantCodeFirst is the constant code of the first row of
// constantDefinitionTable. Each row after it takes the next code.
const constantCodeFirst = 0x1FFFF

// constantDefinition is a CX constant of sys/gl, sys/glfw, sys/gltext or
// sys/al, its name spelled as the library spells it, and its i32 value.
type constantDefinition struct {
	constantName opcodetable.CXBuiltinName
	constantI32  int32
}

// constantDefinitionTable lists the constants ConstantsInit registers, in
// the order of their codes. Read only.
var constantDefinitionTable = [...]constantDefinition{
	// https://www.khronos.org/registry/OpenGL/api/GL/glcorearb.h
	// gl_1_0
	{"gl.DEPTH_BUFFER_BIT", 0x00000100},
	{"gl.STENCIL_BUFFER_BIT", 0x00000400},
	{"gl.COLOR_BUFFER_BIT", 0x00004000},
	{"gl.FALSE", 0},
	{"gl.TRUE", 1},
	{"gl.POINTS", 0x0000},
	{"gl.LINES", 0x0001},
	{"gl.LINE_LOOP", 0x0002},
	{"gl.LINE_STRIP", 0x0003},
	{"gl.TRIANGLES", 0x0004},
	{"gl.TRIANGLE_STRIP", 0x0005},
	{"gl.TRIANGLE_FAN", 0x0006},
	{"gl.QUADS", 0x0007},
	{"gl.NEVER", 0x0200},
	{"gl.LESS", 0x0201},
	{"gl.EQUAL", 0x0202},
	{"gl.LEQUAL", 0x0203},
	{"gl.GREATER", 0x0204},
	{"gl.NOTEQUAL", 0x0205},
	{"gl.GEQUAL", 0x0206},
	{"gl.ALWAYS", 0x0207},
	{"gl.ZERO", 0},
	{"gl.ONE", 1},
	{"gl.SRC_ALPHA", 0x302},
	{"gl.ONE_MINUS_SRC_ALPHA", 0x303},
	{"gl.NONE", 0},
	{"gl.FRONT", 0x404},
	{"gl.BACK", 0x405},
	{"gl.FRONT_AND_BACK", 0x408},
	{"gl.NO_ERROR", 0},
	{"gl.INVALID_ENUM", 0x500},
	{"gl.INVALID_VALUE", 0x501},
	{"gl.INVALID_OPERATION", 0x502},
	{"gl.STACK_OVERFLOW", 0x503},
	{"gl.STACK_UNDERFLOW", 0x504},
	{"gl.OUT_OF_MEMORY", 0x505},
	{"gl.CW", 0x0900},
	{"gl.CCW", 0x0901},
	{"gl.LINE_SMOOTH", 0x0B20},
	{"gl.POLYGON_SMOOTH", 0x0B41},
	{"gl.CULL_FACE", 0x0B44},
	{"gl.CULL_FACE_MODE", 0x0B45},
	{"gl.FRONT_FACE", 0x0B46},
	{"gl.DEPTH_RANGE", 0x0B70},
	{"gl.DEPTH_TEST", 0x0B71},
	{"gl.DEPTH_WRITEMASK", 0x0B72},
	{"gl.DEPTH_CLEAR_VALUE", 0x0B73},
	{"gl.DEPTH_FUNC", 0x0B74},
	{"gl.STENCIL_TEST", 0x0B90},
	{"gl.STENCIL_CLEAR_VALUE", 0x0B91},
	{"gl.STENCIL_FUNC", 0x0B92},
	{"gl.STENCIL_VALUE_MASK", 0x0B93},
	{"gl.STENCIL_FAIL", 0x0B94},
	{"gl.STENCIL_PASS_DEPTH_FAIL", 0x0B95},
	{"gl.STENCIL_PASS_DEPTH_PASS", 0x0B96},
	{"gl.STENCIL_REF", 0x0B97},
	{"gl.STENCIL_WRITE_MASK", 0x0B98},
	{"gl.DITHER", 0x0BD0},
	{"gl.BLEND", 0x0BE2},
	{"gl.SCISSOR_TEST", 0x0C11},
	{"gl.POLYGON_SMOOTH_HINT", 0x0C53},
	{"gl.TEXTURE_2D", 0x0DE1},
	{"gl.TEXTURE_WIDTH", 0x1000},
	{"gl.TEXTURE_HEIGHT", 0x1001},
	{"gl.DONT_CARE", 0x1100},
	{"gl.BYTE", 0x1400},
	{"gl.UNSIGNED_BYTE", 0x1401},
	{"gl.SHORT", 0x1402},
	{"gl.UNSIGNED_SHORT", 0x1403},
	{"gl.INT", 0x1404},
	{"gl.UNSIGNED_INT", 0x1405},
	{"gl.FLOAT", 0x1406},
	{"gl.INVERT", 0x150A},
	{"gl.TEXTURE", 0x1702},
	{"gl.COLOR", 0x1800},
	{"gl.DEPTH", 0x1801},
	{"gl.STENCIL", 0x1802},
	{"gl.STENCIL_INDEX", 0x1901},
	{"gl.DEPTH_COMPONENT", 0x1902},
	{"gl.RED", 0x1903},
	{"gl.RGB", 0x1907},
	{"gl.RGBA", 0x1908},
	{"gl.KEEP", 0x1E00},
	{"gl.REPLACE", 0x1E01},
	{"gl.INCR", 0x1E02},
	{"gl.DECR", 0x1E03},
	{"gl.NEAREST", 0x2600},
	{"gl.LINEAR", 0x2601},
	{"gl.NEAREST_MIPMAP_NEAREST", 0x2700},
	{"gl.LINEAR_MIPMAP_NEAREST", 0x2701},
	{"gl.NEAREST_MIPMAP_LINEAR", 0x2702},
	{"gl.LINEAR_MIPMAP_LINEAR", 0x2703},
	{"gl.TEXTURE_MAG_FILTER", 0x2800},
	{"gl.TEXTURE_MIN_FILTER", 0x2801},
	{"gl.TEXTURE_WRAP_S", 0x2802},
	{"gl.TEXTURE_WRAP_T", 0x2803},
	{"gl.REPEAT", 0x2901},

	// gl_1_1
	{"gl.RGBA8", 0x8058},
	{"gl.VERTEX_ARRAY", 0x8074},

	// gl_1_2
	{"gl.TEXTURE_WRAP_R", 0x8072},
	{"gl.CLAMP_TO_EDGE", 0x812F},

	// gl_1_3
	{"gl.TEXTURE0", 0x84C0},
	{"gl.MULTISAMPLE_ARB", 0x809D}, // remove _ARB
	{"gl.TEXTURE_CUBE_MAP", 0x8513},
	{"gl.TEXTURE_CUBE_MAP_POSITIVE_X", 0x8515},
	{"gl.TEXTURE_CUBE_MAP_NEGATIVE_X", 0x8516},
	{"gl.TEXTURE_CUBE_MAP_POSITIVE_Y", 0x8517},
	{"gl.TEXTURE_CUBE_MAP_NEGATIVE_Y", 0x8518},
	{"gl.TEXTURE_CUBE_MAP_POSITIVE_Z", 0x8519},
	{"gl.TEXTURE_CUBE_MAP_NEGATIVE_Z", 0x851A},
	{"gl.CLAMP_TO_BORDER", 0x812D},

	// gl_1_4
	{"gl.DEPTH_COMPONENT16", 0x81A5},
	{"gl.DEPTH_COMPONENT24", 0x81A6},
	{"gl.DEPTH_COMPONENT32", 0x81A7},
	{"gl.MIRRORED_REPEAT", 0x8370},
	{"gl.INCR_WRAP", 0x8507},
	{"gl.DECR_WRAP", 0x8508},

	// gl_1_5
	{"gl.ARRAY_BUFFER", 0x8892},
	{"gl.ELEMENT_ARRAY_BUFFER", 0x8893},
	{"gl.STREAM_DRAW", 0x88E0},
	{"gl.STREAM_READ", 0x88E1},
	{"gl.STREAM_COPY", 0x88E2},
	{"gl.STATIC_DRAW", 0x88E4},
	{"gl.STATIC_READ", 0x88E5},
	{"gl.STATIC_COPY", 0x88E6},
	{"gl.DYNAMIC_DRAW", 0x88E8},
	{"gl.DYNAMIC_READ", 0x88E9},
	{"gl.DYNAMIC_COPY", 0x88EA},

	// gl_2_0
	{"gl.STENCIL_BACK_FUNC", 0x8800},
	{"gl.STENCIL_BACK_FAIL", 0x8801},
	{"gl.STENCIL_BACK_PASS_DEPTH_FAIL", 0x8802},
	{"gl.STENCIL_BACK_PASS_DEPTH_PASS", 0x8803},
	{"gl.FRAGMENT_SHADER", 0x8B30},
	{"gl.VERTEX_SHADER", 0x8B31},
	{"gl.COMPILE_STATUS", 0x8B81},
	{"gl.LINK_STATUS", 0x8B82},
	{"gl.INFO_LOG_LENGTH", 0x8B84},
	{"gl.STENCIL_BACK_REF", 0x8CA3},
	{"gl.STENCIL_BACK_VALUE_MASK", 0x8CA4},
	{"gl.STENCIL_BACK_WRITEMASK", 0x8CA5},

	// gl_3_0
	{"gl.RGBA16F", 0x881A},
	{"gl.RGB16F", 0x881B},
	{"gl.DEPTH_COMPONENT32F", 0x8CAC},
	{"gl.DEPTH32F_STENCIL8", 0x8CAD},
	{"gl.FRAMEBUFFER_UNDEFINED", 0x8219},
	{"gl.DEPTH_STENCIL_ATTACHMENT", 0x821A},
	{"gl.DEPTH_STENCIL", 0x84F9},
	{"gl.UNSIGNED_INT_24_8", 0x84FA},
	{"gl.DEPTH24_STENCIL8", 0x88F0},
	{"gl.FRAMEBUFFER_COMPLETE", 0x8CD5},
	{"gl.FRAMEBUFFER_INCOMPLETE_ATTACHMENT", 0x8CD6},
	{"gl.FRAMEBUFFER_INCOMPLETE_MISSING_ATTACHMENT", 0x8CD7},
	{"gl.FRAMEBUFFER_INCOMPLETE_DRAW_BUFFER", 0x8CDB},
	{"gl.FRAMEBUFFER_INCOMPLETE_READ_BUFFER", 0x8CDC},
	{"gl.FRAMEBUFFER_UNSUPPORTED", 0x8CDD},
	{"gl.COLOR_ATTACHMENT0", 0x8CE0},
	{"gl.DEPTH_ATTACHMENT", 0x8D00},
	{"gl.STENCIL_ATTACHMENT", 0x8D20},
	{"gl.FRAMEBUFFER", 0x8D40},
	{"gl.RENDERBUFFER", 0x8D41},
	{"gl.FRAMEBUFFER_INCOMPLETE_MULTISAMPLE", 0x8D56},
	{"gl.STENCIL_INDEX1", 0x8D46},
	{"gl.STENCIL_INDEX4", 0x8D47},
	{"gl.STENCIL_INDEX8", 0x8D48},
	{"gl.STENCIL_INDEX16", 0x8D49},
	{"gl.HALF_FLOAT", 0x140B},
	{"gl.R8", 0x8229},

	// gl_3_2
	{"gl.FRAMEBUFFER_INCOMPLETE_LAYER_TARGETS", 0x8DA8},

	// gl_4_4
	{"gl.MIRROR_CLAMP_TO_EDGE", 0x8743},

	// Fixed pipeline. Deprecated ?
	{"gl.POLYGON", 9},
	{"gl.MODELVIEW", 5888},
	{"gl.PROJECTION", 5889},
	{"gl.MODELVIEW_MATRIX", 2982},
	{"gl.LIGHTING", 2896},
	{"gl.LIGHT0", 16384},
	{"gl.AMBIENT", 4608},
	{"gl.DIFFUSE", 4609},
	{"gl.POSITION", 4611},
	{"gl.TEXTURE_ENV", 8960},
	{"gl.TEXTURE_ENV_MODE", 8704},
	{"gl.MODULATE", 8448},
	{"gl.DECAL", 8449},
	{"gl.POINT_SMOOTH", 2832},

	// glfw
	{"glfw.False", 0},
	{"glfw.True", 1},
	{"glfw.Press", 1},
	{"glfw.Release", 0},
	{"glfw.Repeat", 2},
	{"glfw.KeyUnknown", -1},
	{"glfw.Cursor", 208897},
	{"glfw.StickyKeys", 208898},
	{"glfw.StickyMouseButtons", 208899},
	{"glfw.CursorNormal", 212993},
	{"glfw.CursorHidden", 212994},
	{"glfw.CursorDisabled", 212995},
	{"glfw.Resizable", 131075},
	{"glfw.ContextVersionMajor", 139266},
	{"glfw.ContextVersionMinor", 139267},
	{"glfw.OpenGLProfile", 139272},
	{"glfw.OpenGLCoreProfile", 204801},
	{"glfw.OpenGLForwardCompat", 139270},
	{"glfw.MouseButtonLast", 7},
	{"glfw.MouseButtonLeft", 0},
	{"glfw.MouseButtonRight", 1},
	{"glfw.MouseButtonMiddle", 2},
	{"glfw.CocoaRetinaFramebuffer", 0x23001},
	{"glfw.ScaleToMonitor", 0x2200C},

	// gltext
	{"gltext.LeftToRight", 0},
	{"gltext.RightToLeft", 1},
	{"gltext.TopToBottom", 2},
	// openal
	{"al.InvalidName", 0xA001},
	{"al.InvalidEnum", 0xA002},
	{"al.InvalidValue", 0xA003},
	{"al.InvalidOperation", 0xA004},
	{"al.OutOfMemory", 0xA005},
	{"al.InverseDistance", 0xD001},
	{"al.InverseDistanceClamped", 0xD002},
	{"al.LinearDistance", 0xD003},
	{"al.LinearDistanceClamped", 0xD004},
	{"al.ExponentDistance", 0xD005},
	{"al.ExponentDistanceClamped", 0xD006},
	{"al.Initial", 0x1011},
	{"al.Playing", 0x1012},
	{"al.Paused", 0x1013},
	{"al.Stopped", 0x1014},
	{"al.FormatMono8", 0x1100},
	{"al.FormatMono16", 0x1101},
	{"al.FormatStereo8", 0x1102},
	{"al.FormatStereo16", 0x1103},
	{"al.WavFormatPCM", 1},
	{"al.WavFormatIEEEFloat", 3},

	// gl_3_0, float render targets and transform feedback for programs
	// that compute on the GPU. Added after the others, so no code moves.
	{"gl.RGBA32F", 0x8814},
	{"gl.RGB32F", 0x8815},
	{"gl.R16F", 0x822D},
	{"gl.R32F", 0x822E},
	{"gl.RG16F", 0x822F},
	{"gl.RG32F", 0x8230},
	{"gl.RG", 0x8227},
	{"gl.COLOR_ATTACHMENT1", 0x8CE1},
	{"gl.COLOR_ATTACHMENT2", 0x8CE2},
	{"gl.COLOR_ATTACHMENT3", 0x8CE3},
	{"gl.READ_FRAMEBUFFER", 0x8CA8},
	{"gl.DRAW_FRAMEBUFFER", 0x8CA9},
	{"gl.RASTERIZER_DISCARD", 0x8C89},
	{"gl.TRANSFORM_FEEDBACK", 0x8E22},
	{"gl.TRANSFORM_FEEDBACK_BUFFER", 0x8C8E},
	{"gl.INTERLEAVED_ATTRIBS", 0x8C8C},
	{"gl.SEPARATE_ATTRIBS", 0x8C8D},
}

// ConstantsInit registers the gl.*, glfw.*, gltext.* and al.* constants
// through constantAdd, ConstI32Add of the compiler.
func ConstantsInit(constantAdd func(code int, constantName opcodetable.CXBuiltinName, constantI32 int32)) {
	for constantIndex, constant := range constantDefinitionTable {
		constantAdd(constantCodeFirst+constantIndex, constant.constantName, constant.constantI32)
	}
}

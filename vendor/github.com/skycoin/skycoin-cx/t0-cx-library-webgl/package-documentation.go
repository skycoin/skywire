// Package webgl runs the OpenGL calls of sys/gl on a WebGL2 context in a
// browser, for cx built with the cxfx tag for js/wasm. The functions keep the
// names and arguments of go-gl, which the desktop build calls. The fixed
// function pipeline (Begin, End, the matrix stacks) is drawn by a shader of
// this package. The context is the one t0-cx-library-glfw made current.
//
// A program computes on the GPU with the same calls as on the desktop. Init
// enables EXT_color_buffer_float, because float color attachments such as
// RGBA32F are core in OpenGL 3.0 but an extension of WebGL2, and without it
// they are FRAMEBUFFER_INCOMPLETE_ATTACHMENT. ExtensionEnable enables any other
// extension. PixelsRead and BufferBytesRead copy into the bytes of a CX
// slice, through a typed array of the pixel kind. Transform feedback objects
// keep their uint32 names in a NameTable, as buffers and textures do.
package webgl

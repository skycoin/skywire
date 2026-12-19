// SPDX-License-Identifier: Unlicense OR MIT

// Package glimage paints pictures an app draws itself with OpenGL ES 3 or
// WebGL 2, such as a 3D view, as images in Gio's frame.
//
// The app's Drawer is called during Gio's frame with Gio's own GL context
// and a framebuffer holding a texture of the op's size. Gio samples the
// texture as an image, with texel row 0 at the image's top, so the app
// draws with y pointing down. The texture is sRGB: what the app writes is
// taken as linear light and encoded.
//
// Gio sets back the framebuffer, viewport, program, vertex array, array
// buffer, the textures on units 0 and 1 and the active unit, blending, the
// clear color and the unpack row length after the call. A Drawer draws with
// vertex arrays of its own and sets back anything else it changes, such as
// DEPTH_TEST, SCISSOR_TEST, CULL_FACE, the blend equation and the color mask.
//
// Backends other than OpenGL (Vulkan, Direct3D, Metal), and OpenGL ES 2
// and WebGL 1, do not call the Drawer and paint nothing; a Fallback is
// told so.
package glimage

import (
	"image"

	"github.com/0magnet/gio/internal/gl"
	"github.com/0magnet/gio/op/paint"
)

// The GL types the Functions take.
type (
	Functions   = gl.Functions
	Attrib      = gl.Attrib
	Enum        = gl.Enum
	Buffer      = gl.Buffer
	Framebuffer = gl.Framebuffer
	Program     = gl.Program
	Shader      = gl.Shader
	Texture     = gl.Texture
	Uniform     = gl.Uniform
	VertexArray = gl.VertexArray
)

// Drawer draws an image with GL.
type Drawer interface {
	// DrawGL draws the image into fbo, which is bound, size pixels with
	// the viewport set to all of it. It is called at most once a frame,
	// in every frame the op is painted in.
	DrawGL(f *Functions, fbo Framebuffer, size image.Point)
}

// Fallback is a Drawer that is told when the backend cannot call DrawGL:
// Vulkan, Direct3D and Metal, and OpenGL ES 2 or WebGL 1, which lack the
// GLSL ES 3.00 a Drawer is written in. It can then show its image some
// other way. DrawGLUnavailable is called in place of DrawGL, at most once
// a frame.
type Fallback interface {
	DrawGLUnavailable()
}

// ImageOp is an ImageOp of size whose pixels d draws.
func ImageOp(size image.Point, d Drawer) paint.ImageOp {
	return paint.NewExternalImageOp(size, d)
}

// ProgramNew compiles and links a program from GLSL sources, binding
// attribs to locations 0, 1 and on.
func ProgramNew(f *Functions, vertex, fragment string, attribs []string) (Program, error) {
	return gl.CreateProgram(f, vertex, fragment, attribs)
}

package webgl

import (
	"strconv"
	"strings"
)

// The names a #version 1xx shader reads in place of the built in variables
// of the compatibility profile, which GLSL ES does not have.
const (
	shaderVertexAttributeName     = "cxfxVertex"
	shaderModelViewUniformName    = "cxfxModelViewMatrix"
	shaderProjectionUniformName   = "cxfxProjectionMatrix"
	shaderCompatibilityAttributes = "attribute vec4 cxfxVertex;\nuniform mat4 cxfxModelViewMatrix;\nuniform mat4 cxfxProjectionMatrix;\n"
)

// ShaderSourceTranslate returns desktop GLSL source as GLSL ES for WebGL2.
// #version 130 and later become #version 300 es. Older source becomes GLSL
// ES 1.00, with gl_Vertex, gl_ModelViewMatrix, gl_ProjectionMatrix and
// gl_ModelViewProjectionMatrix read from an attribute and two uniforms that
// the draw calls set.
func ShaderSourceTranslate(kind uint32, source string) string {
	version, body := shaderSourceVersionSplit(source)
	if version >= 130 {
		return "#version 300 es\nprecision highp float;\nprecision highp int;\n" + body
	}
	if kind == enumVertexShader {
		replacer := strings.NewReplacer(
			"gl_ModelViewProjectionMatrix", "("+shaderProjectionUniformName+" * "+shaderModelViewUniformName+")",
			"gl_ModelViewMatrix", shaderModelViewUniformName,
			"gl_ProjectionMatrix", shaderProjectionUniformName,
			"gl_Vertex", shaderVertexAttributeName,
		)
		return shaderCompatibilityAttributes + replacer.Replace(body)
	}
	return "precision mediump float;\n" + body
}

// shaderSourceVersionSplit returns the number of the #version line of source,
// 0 without one, and the source without that line.
func shaderSourceVersionSplit(source string) (int, string) {
	trimmed := strings.TrimLeft(source, " \t\r\n")
	if !strings.HasPrefix(trimmed, "#version") {
		return 0, source
	}
	line, rest, _ := strings.Cut(trimmed, "\n")
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return 0, rest
	}
	version, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0, rest
	}
	return version, rest
}

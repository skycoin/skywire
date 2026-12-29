package webgl

import (
	"syscall/js"
)

// NameTable maps the uint32 names of OpenGL to the objects of WebGL. Name 0
// is no object, as in OpenGL.
type NameTable struct {
	NameTableObjects []js.Value
}

// NameTableAdd keeps webglObject and returns its glName.
func (table *NameTable) NameTableAdd(webglObject js.Value) uint32 {
	if len(table.NameTableObjects) == 0 {
		table.NameTableObjects = append(table.NameTableObjects, js.Null())
	}
	table.NameTableObjects = append(table.NameTableObjects, webglObject)
	return uint32(len(table.NameTableObjects) - 1)
}

// NameTableObject returns the webglObject of glName, null for 0 or an unknown glName.
func (table *NameTable) NameTableObject(glName uint32) js.Value {
	if glName == 0 || int(glName) >= len(table.NameTableObjects) {
		return js.Null()
	}
	return table.NameTableObjects[glName]
}

// NameTableRemove forgets glName and returns its webglObject.
func (table *NameTable) NameTableRemove(glName uint32) js.Value {
	webglObject := table.NameTableObject(glName)
	if glName != 0 && int(glName) < len(table.NameTableObjects) {
		table.NameTableObjects[glName] = js.Null()
	}
	return webglObject
}
